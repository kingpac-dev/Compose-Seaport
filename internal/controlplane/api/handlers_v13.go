package api

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/auth"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/endpoints"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/finops"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/iac"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

func clampTelemetryDays(raw string) int {
	days, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || days <= 0 {
		return 30
	}
	if days > 90 {
		return 90
	}
	return days
}

func (s *Server) queryNodeTelemetrySamples(ctx context.Context, nodeID string, days int) ([]finops.Sample, error) {
	sinceMs := db.NowMillis() - int64(days)*24*3600*1000
	rows, err := s.Store.Query(ctx,
		`SELECT sampled_at, memory_current, memory_actual, memory_shmem, shmem_ratio_pct, cfs_throttle_pct, disk_free_bytes, disk_total_bytes
		 FROM telemetry_samples
		 WHERE node_id = ? AND sampled_at >= ?
		 ORDER BY sampled_at ASC
		 LIMIT 2000`,
		nodeID, sinceMs,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]finops.Sample, 0)
	for rows.Next() {
		var sm finops.Sample
		var memCur, memAct, memShm, dFree, dTot int64
		if err := rows.Scan(&sm.SampledAt, &memCur, &memAct, &memShm, &sm.ShmemRatioPct, &sm.CFSThrottlePct, &dFree, &dTot); err == nil {
			if memCur > 0 {
				sm.MemoryCurrent = uint64(memCur)
			}
			if memAct > 0 {
				sm.MemoryActual = uint64(memAct)
			}
			if memShm > 0 {
				sm.MemoryShmem = uint64(memShm)
			}
			if dFree > 0 {
				sm.DiskFreeBytes = uint64(dFree)
			}
			if dTot > 0 {
				sm.DiskTotalBytes = uint64(dTot)
			}
			out = append(out, sm)
		}
	}
	return out, rows.Err()
}

func (s *Server) handleNodeTelemetryHistory(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	nodeID := r.PathValue("id")
	n, err := s.Store.GetNode(r.Context(), nodeID)
	if err != nil || n == nil {
		writeError(w, http.StatusNotFound, "node not found")
		return
	}
	if !claims.IsSuperAdmin && !s.Auth.RBAC.Enforce(claims, n.OrgID, "*", "*", "node/*", "read") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	days := clampTelemetryDays(r.URL.Query().Get("days"))
	samples, err := s.queryNodeTelemetrySamples(r.Context(), nodeID, days)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	report := finops.AnalyzeNode(n.ID, n.Name, samples, days)
	writeJSON(w, http.StatusOK, map[string]any{
		"node_id": nodeID,
		"days":    days,
		"items":   samples,
		"report":  report,
	})
}

func (s *Server) handleFinOpsRecommendations(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := s.resolveDefaultOrgIDForClaims(r, claims)
	if orgID == "" {
		writeError(w, http.StatusBadRequest, "org_id is required")
		return
	}
	if !claims.IsSuperAdmin && !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "node/*", "read") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	days := clampTelemetryDays(r.URL.Query().Get("days"))
	nodes, err := s.Store.ListNodes(r.Context(), orgID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	reports := make([]finops.NodeRightSizingReport, 0, len(nodes))
	var totalSavings float64
	for _, n := range nodes {
		samples, err := s.queryNodeTelemetrySamples(r.Context(), n.ID, days)
		if err != nil {
			continue
		}
		rep := finops.AnalyzeNode(n.ID, n.Name, samples, days)
		totalSavings += rep.EstimatedMonthlySavingsUSD
		reports = append(reports, rep)
	}

	writeJSON(w, http.StatusOK, finops.OrgFinOpsSummary{
		OrgID:                           orgID,
		WindowDays:                      days,
		TotalEstimatedMonthlySavingsUSD: math.Round(totalSavings*100) / 100,
		Nodes:                           reports,
	})
}

func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	allowedOrgs := map[string]bool{}
	isGlobalAdmin := claims.IsSuperAdmin
	if !isGlobalAdmin {
		bindings, err := s.Store.ListRoleBindings(r.Context(), claims.UserID)
		if err != nil {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
		hasAdmin := false
		for _, b := range bindings {
			if b.Role == "superadmin" && (b.OrgID == "*" || b.OrgID == "") {
				isGlobalAdmin = true
				hasAdmin = true
				break
			}
			if b.Role == "org_admin" && b.ProjectID == "*" && b.EnvID == "*" {
				hasAdmin = true
				if b.OrgID == "*" {
					isGlobalAdmin = true
				} else if b.OrgID != "" {
					allowedOrgs[b.OrgID] = true
				}
			}
		}
		if !hasAdmin {
			writeError(w, http.StatusForbidden, "org_admin or superadmin required")
			return
		}
	}

	type nodeMeta struct {
		id, orgID, name, status string
	}
	var nodes []nodeMeta
	nRows, err := s.Store.Query(r.Context(), `
		SELECT n.id, n.org_id, n.name, CASE WHEN nm.node_id IS NOT NULL THEN 'maintenance' ELSE n.status END
		FROM nodes n
		LEFT JOIN node_maintenance nm ON nm.node_id = n.id`)
	if err == nil {
		for nRows.Next() {
			var nm nodeMeta
			if scanErr := nRows.Scan(&nm.id, &nm.orgID, &nm.name, &nm.status); scanErr == nil {
				if isGlobalAdmin || allowedOrgs[nm.orgID] {
					nodes = append(nodes, nm)
				}
			}
		}
		_ = nRows.Close()
	}
	nodesOnline := 0
	for _, nm := range nodes {
		if nm.status == "online" {
			nodesOnline++
		}
	}

	stacksTotal := 0
	if isGlobalAdmin {
		_ = s.Store.QueryRow(r.Context(), `SELECT COUNT(*) FROM stacks`).Scan(&stacksTotal)
	} else {
		for oid := range allowedOrgs {
			var c int
			if err := s.Store.QueryRow(r.Context(),
				`SELECT COUNT(*) FROM stacks s JOIN environments e ON e.id = s.env_id JOIN projects p ON p.id = e.project_id WHERE p.org_id = ?`, oid,
			).Scan(&c); err == nil {
				stacksTotal += c
			}
		}
	}

	jobCounts := map[string]int{}
	if isGlobalAdmin {
		jRows, jErr := s.Store.Query(r.Context(), `SELECT state, COUNT(*) FROM job_queue_leases GROUP BY state`)
		if jErr == nil {
			for jRows.Next() {
				var st string
				var cnt int
				if scanErr := jRows.Scan(&st, &cnt); scanErr == nil {
					jobCounts[st] = cnt
				}
			}
			_ = jRows.Close()
		}
	} else {
		for oid := range allowedOrgs {
			jRows, jErr := s.Store.Query(r.Context(),
				`SELECT j.state, COUNT(*) FROM job_queue_leases j JOIN nodes n ON n.id = j.server_partition WHERE n.org_id = ? GROUP BY j.state`, oid,
			)
			if jErr == nil {
				for jRows.Next() {
					var st string
					var cnt int
					if scanErr := jRows.Scan(&st, &cnt); scanErr == nil {
						jobCounts[st] += cnt
					}
				}
				_ = jRows.Close()
			}
		}
	}

	var out strings.Builder
	out.WriteString("# HELP seaport_nodes_total Total registered runtime and build nodes\n")
	out.WriteString("# TYPE seaport_nodes_total gauge\n")
	out.WriteString(fmt.Sprintf("seaport_nodes_total %d\n", len(nodes)))

	out.WriteString("# HELP seaport_nodes_online Number of online nodes\n")
	out.WriteString("# TYPE seaport_nodes_online gauge\n")
	out.WriteString(fmt.Sprintf("seaport_nodes_online %d\n", nodesOnline))

	out.WriteString("# HELP seaport_stacks_total Total managed compose stacks\n")
	out.WriteString("# TYPE seaport_stacks_total gauge\n")
	out.WriteString(fmt.Sprintf("seaport_stacks_total %d\n", stacksTotal))

	out.WriteString("# HELP seaport_jobs_total Background queue jobs grouped by state\n")
	out.WriteString("# TYPE seaport_jobs_total gauge\n")
	states := make([]string, 0, len(jobCounts))
	for st := range jobCounts {
		states = append(states, st)
	}
	sort.Strings(states)
	for _, st := range states {
		out.WriteString(fmt.Sprintf("seaport_jobs_total{state=%q} %d\n", st, jobCounts[st]))
	}

	out.WriteString("# HELP seaport_node_memory_actual_bytes Latest actual node memory consumption in bytes\n")
	out.WriteString("# TYPE seaport_node_memory_actual_bytes gauge\n")
	out.WriteString("# HELP seaport_node_shmem_ratio_pct Latest node tmpfs/shmem ratio percentage\n")
	out.WriteString("# TYPE seaport_node_shmem_ratio_pct gauge\n")
	out.WriteString("# HELP seaport_node_cfs_throttle_pct Latest node CPU CFS throttle percentage\n")
	out.WriteString("# TYPE seaport_node_cfs_throttle_pct gauge\n")

	for _, nm := range nodes {
		var memAct int64
		var shmem, cfs float64
		err := s.Store.QueryRow(r.Context(),
			`SELECT memory_actual, shmem_ratio_pct, cfs_throttle_pct FROM telemetry_samples WHERE node_id = ? ORDER BY sampled_at DESC LIMIT 1`,
			nm.id,
		).Scan(&memAct, &shmem, &cfs)
		if err != nil {
			continue
		}
		out.WriteString(fmt.Sprintf("seaport_node_memory_actual_bytes{node_id=%q,node_name=%q} %d\n", nm.id, nm.name, memAct))
		out.WriteString(fmt.Sprintf("seaport_node_shmem_ratio_pct{node_id=%q,node_name=%q} %.2f\n", nm.id, nm.name, shmem))
		out.WriteString(fmt.Sprintf("seaport_node_cfs_throttle_pct{node_id=%q,node_name=%q} %.2f\n", nm.id, nm.name, cfs))
	}

	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(out.String()))
}

func (s *Server) handleExportIaCHCL(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := s.resolveDefaultOrgIDForClaims(r, claims)
	if orgID == "" {
		writeError(w, http.StatusBadRequest, "org_id is required")
		return
	}
	if !claims.IsSuperAdmin &&
		!s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "stack/*", "read") &&
		!s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "endpoint/*", "read") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}

	orgs, err := s.Store.ListOrganizations(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var targetOrg *types.Organization
	for i := range orgs {
		if orgs[i].ID == orgID {
			targetOrg = &orgs[i]
			break
		}
	}
	if targetOrg == nil {
		writeError(w, http.StatusNotFound, "organization not found")
		return
	}

	projects, err := s.Store.ListProjects(r.Context(), orgID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	envsByProj := make(map[string][]types.Environment, len(projects))
	for _, p := range projects {
		envs, _ := s.Store.ListEnvironments(r.Context(), p.ID)
		envsByProj[p.ID] = envs
	}

	eps, err := s.Endpoints.ListEndpoints(r.Context(), endpoints.ListFilter{OrgID: orgID})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	var regs []iac.RegistrySnapshot
	rRows, rErr := s.Store.Query(r.Context(), `SELECT id, name, provider, url, username, secret_id, tls_skip_verify FROM registries WHERE org_id = ?`, orgID)
	if rErr == nil {
		for rRows.Next() {
			var rs iac.RegistrySnapshot
			var secID string
			var tlsSkip int
			if scanErr := rRows.Scan(&rs.ID, &rs.Name, &rs.Provider, &rs.URL, &rs.Username, &secID, &tlsSkip); scanErr == nil {
				rs.HasSecret = secID != ""
				rs.TLSSkipVerify = tlsSkip == 1
				regs = append(regs, rs)
			}
		}
		_ = rRows.Close()
	}

	var routes []iac.ProxyRouteSnapshot
	var routeStackIDs []string
	rtRows, rtErr := s.Store.Query(r.Context(), `
		SELECT r.id, st.id, st.name, r.driver, r.domains_json, r.upstream_addrs_json, r.enable_tls, r.challenge_type, r.dns_provider,
		       COALESCE(p.geo_region, 'global'), COALESCE(p.lb_policy, 'first'), COALESCE(p.health_path, ''),
		       COALESCE(p.health_interval_sec, 15), COALESCE(p.failover_addrs_json, '[]')
		FROM proxy_routes r
		JOIN stacks st ON st.id = r.stack_id
		JOIN environments e ON e.id = st.env_id
		JOIN projects pr ON pr.id = e.project_id
		LEFT JOIN proxy_route_policies p ON p.route_id = r.id
		WHERE pr.org_id = ?`, orgID)
	if rtErr == nil {
		for rtRows.Next() {
			var rt iac.ProxyRouteSnapshot
			var stackID, domJ, upJ, failJ string
			var tlsInt int
			if scanErr := rtRows.Scan(
				&rt.ID, &stackID, &rt.StackName, &rt.Driver, &domJ, &upJ, &tlsInt, &rt.ChallengeType, &rt.DNSProvider,
				&rt.GeoRegion, &rt.LBPolicy, &rt.HealthCheckPath, &rt.HealthIntervalSec, &failJ,
			); scanErr == nil {
				rt.EnableTLS = tlsInt == 1
				_ = json.Unmarshal([]byte(domJ), &rt.Domains)
				_ = json.Unmarshal([]byte(upJ), &rt.UpstreamAddrs)
				_ = json.Unmarshal([]byte(failJ), &rt.FailoverAddrs)
				routes = append(routes, rt)
				routeStackIDs = append(routeStackIDs, stackID)
			}
		}
		_ = rtRows.Close()
	}
	visibleRoutes := make([]iac.ProxyRouteSnapshot, 0, len(routes))
	for i, rt := range routes {
		if adminOnly, aerr := s.Store.IsStackAdminOnly(r.Context(), routeStackIDs[i]); aerr == nil && adminOnly {
			if ok, _, _ := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, routeStackIDs[i], "read"); !ok {
				continue
			}
		}
		visibleRoutes = append(visibleRoutes, rt)
	}

	hclText := iac.GenerateHCL(iac.OrgSnapshot{
		Org:          *targetOrg,
		Projects:     projects,
		Environments: envsByProj,
		Endpoints:    eps,
		Registries:   regs,
		ProxyRoutes:  visibleRoutes,
	})

	slug := targetOrg.Slug
	if slug == "" {
		slug = "org"
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="seaport-%s.tf"`, slug))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(hclText))
}
