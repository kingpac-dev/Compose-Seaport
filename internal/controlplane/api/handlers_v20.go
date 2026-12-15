package api

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strings"

	"github.com/kingpac-dev/compose-seaport/internal/builder/scanner"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/auth"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/endpoints"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

type postureCheck struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Status      string `json:"status"` // pass, warn, fail
	Earned      int    `json:"earned"`
	Max         int    `json:"max"`
	Detail      string `json:"detail"`
	Remediation string `json:"remediation,omitempty"`
}

func (s *Server) handleSecurityPosture(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := s.resolveDefaultOrgIDForClaims(r, claims)
	if orgID == "" {
		writeError(w, http.StatusBadRequest, "org_id is required")
		return
	}
	if !s.isOrgAdminOrSuper(r.Context(), claims, orgID) {
		writeError(w, http.StatusForbidden, "org_admin or superadmin required")
		return
	}

	checks := make([]postureCheck, 0, 8)
	now := db.NowMillis()

	// 1. Master KEK (20 pts)
	kekCheck := postureCheck{
		ID: "master_kek", Title: "Envelope Vault Master KEK", Max: 20,
	}
	if s.Cfg.KEKConfigured {
		kekCheck.Status = "pass"
		kekCheck.Earned = 20
		kekCheck.Detail = "Persistent 32-byte SEAPORT_MASTER_KEK configured."
	} else {
		kekCheck.Status = "fail"
		kekCheck.Earned = 0
		kekCheck.Detail = "Using ephemeral development KEK; encrypted secrets will not survive process restart with a new key."
		kekCheck.Remediation = "Set a 32-byte hex or base64 SEAPORT_MASTER_KEK in your Control Plane environment."
	}
	checks = append(checks, kekCheck)

	// 2. HTTPS / Public TLS (10 pts)
	tlsCheck := postureCheck{
		ID: "tls_public_url", Title: "Control Plane HTTPS / Public URL", Max: 10,
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(s.Cfg.PublicURL)), "https://") {
		tlsCheck.Status = "pass"
		tlsCheck.Earned = 10
		tlsCheck.Detail = fmt.Sprintf("Public URL enforces TLS (%s).", s.Cfg.PublicURL)
	} else {
		tlsCheck.Status = "warn"
		tlsCheck.Earned = 0
		tlsCheck.Detail = fmt.Sprintf("Public URL is not HTTPS (%q).", s.Cfg.PublicURL)
		tlsCheck.Remediation = "Configure SEAPORT_PUBLIC_URL with https:// behind Caddy Auto-TLS or an enterprise TLS terminator."
	}
	checks = append(checks, tlsCheck)

	// 3. OIDC / SSO (10 pts)
	oidcCheck := postureCheck{
		ID: "oidc_sso", Title: "Enterprise OIDC / SSO", Max: 10,
	}
	var oidcRaw string
	oidcEnabled := false
	if err := s.Store.QueryRow(r.Context(), `SELECT value FROM settings WHERE key = 'oidc_config'`).Scan(&oidcRaw); err == nil && oidcRaw != "" {
		var parsed struct {
			Enabled bool `json:"enabled"`
		}
		if json.Unmarshal([]byte(oidcRaw), &parsed) == nil && parsed.Enabled {
			oidcEnabled = true
		}
	}
	if oidcEnabled {
		oidcCheck.Status = "pass"
		oidcCheck.Earned = 10
		oidcCheck.Detail = "OIDC SSO authentication is enabled."
	} else {
		oidcCheck.Status = "warn"
		oidcCheck.Earned = 0
		oidcCheck.Detail = "Local password login only; OIDC SSO is disabled."
		oidcCheck.Remediation = "Configure Keycloak/Authentik/Entra OIDC under Governance & Settings."
	}
	checks = append(checks, oidcCheck)

	// 4. Backup Coverage for Org Stacks (15 pts)
	var stackCount, coveredStacks int
	_ = s.Store.QueryRow(r.Context(), `
		SELECT COUNT(*) FROM stacks st
		JOIN environments e ON e.id = st.env_id
		JOIN projects p ON p.id = e.project_id
		WHERE p.org_id = ?`, orgID,
	).Scan(&stackCount)
	_ = s.Store.QueryRow(r.Context(), `
		SELECT COUNT(DISTINCT bc.stack_id) FROM backup_configs bc
		JOIN stacks st ON st.id = bc.stack_id
		JOIN environments e ON e.id = st.env_id
		JOIN projects p ON p.id = e.project_id
		WHERE p.org_id = ?`, orgID,
	).Scan(&coveredStacks)
	backupCheck := postureCheck{
		ID: "backup_coverage", Title: "Stack Backup Policy Coverage", Max: 15,
	}
	if stackCount == 0 {
		backupCheck.Status = "pass"
		backupCheck.Earned = 15
		backupCheck.Detail = "No managed stacks yet (100% coverage by default)."
	} else if coveredStacks >= stackCount {
		backupCheck.Status = "pass"
		backupCheck.Earned = 15
		backupCheck.Detail = fmt.Sprintf("All %d managed stacks have Restic/S3 backup schedules.", stackCount)
	} else {
		backupCheck.Status = "warn"
		backupCheck.Earned = int(math.Round(15 * float64(coveredStacks) / float64(stackCount)))
		backupCheck.Detail = fmt.Sprintf("%d of %d managed stacks have automated backup schedules.", coveredStacks, stackCount)
		backupCheck.Remediation = "Configure S3 + Restic backup policies for remaining production stacks under Nodes & Backups."
	}
	checks = append(checks, backupCheck)

	// 5. Node Health (10 pts)
	nodes, _ := s.Store.ListNodes(r.Context(), orgID)
	onlineNodes, nonOnline := 0, 0
	for _, n := range nodes {
		if n.Status == "online" {
			onlineNodes++
		} else {
			nonOnline++
		}
	}
	nodeCheck := postureCheck{
		ID: "node_health", Title: "Managed Runtime & Build Node Health", Max: 10,
	}
	if len(nodes) == 0 || nonOnline == 0 {
		nodeCheck.Status = "pass"
		nodeCheck.Earned = 10
		nodeCheck.Detail = fmt.Sprintf("All %d registered nodes are online.", len(nodes))
	} else {
		nodeCheck.Status = "warn"
		if onlineNodes >= nonOnline {
			nodeCheck.Earned = 5
		}
		nodeCheck.Detail = fmt.Sprintf("%d online, %d offline/degraded/maintenance across %d nodes.", onlineNodes, nonOnline, len(nodes))
		nodeCheck.Remediation = "Verify outbound mTLS agents or resume cordoned nodes once maintenance finishes."
	}
	checks = append(checks, nodeCheck)

	// 6. API Token Expiry Hygiene (10 pts)
	tokCheck := postureCheck{
		ID: "token_hygiene", Title: "Personal Access Token Expiry Hygiene", Max: 10,
	}
	var totalTok, issueTok int
	if rows, err := s.Store.Query(r.Context(), `
		SELECT DISTINCT at.id, at.expires_at
		FROM api_tokens at
		LEFT JOIN role_bindings rb ON rb.user_id = at.user_id
		WHERE rb.org_id = ? OR rb.org_id = '*'`, orgID,
	); err == nil {
		for rows.Next() {
			var tid string
			var exp int64
			if rows.Scan(&tid, &exp) == nil {
				totalTok++
				if exp == 0 || (exp > 0 && exp < now) {
					issueTok++
				}
			}
		}
		_ = rows.Close()
	}
	if issueTok == 0 {
		tokCheck.Status = "pass"
		tokCheck.Earned = 10
		tokCheck.Detail = fmt.Sprintf("All %d scoped API tokens have valid non-expired lifetimes.", totalTok)
	} else {
		tokCheck.Status = "warn"
		tokCheck.Earned = 5
		tokCheck.Detail = fmt.Sprintf("%d of %d API tokens are non-expiring or already expired.", issueTok, totalTok)
		tokCheck.Remediation = "Revoke stale or non-expiring PATs and mint time-bounded tokens."
	}
	checks = append(checks, tokCheck)

	// 7. Compose Static Security Lint across Org Stacks (15 pts)
	lintCheck := postureCheck{
		ID: "compose_lint", Title: "Compose Manifest Static Security Lint", Max: 15,
	}
	critCount, highCount := 0, 0
	if allStacks, lerr := s.Store.ListStacks(r.Context(), ""); lerr == nil {
		for i := range allStacks {
			st := allStacks[i]
			sOrg, _, serr := s.Store.GetEnvironmentScope(r.Context(), st.EnvID)
			if serr != nil || sOrg != orgID {
				continue
			}
			var composeYAML string
			_ = s.Store.QueryRow(r.Context(),
				`SELECT compose_yaml FROM stack_revisions WHERE stack_id = ? ORDER BY revision_num DESC LIMIT 1`, st.ID,
			).Scan(&composeYAML)
			if strings.TrimSpace(composeYAML) == "" {
				files := s.readStackFilesWithRevisionFallback(r.Context(), &st)
				composeYAML = files.ComposeYAML
			}
			if strings.TrimSpace(composeYAML) == "" {
				continue
			}
			if findings, ferr := scanner.LintComposeSecurity(composeYAML, false); ferr == nil {
				for _, f := range findings {
					if f.Severity == "critical" {
						critCount++
					} else if f.Severity == "high" {
						highCount++
					}
				}
			}
		}
	}
	if critCount == 0 && highCount == 0 {
		lintCheck.Status = "pass"
		lintCheck.Earned = 15
		lintCheck.Detail = "No critical (privileged) or high (host network) risks detected in org Compose files."
	} else {
		lintCheck.Status = "fail"
		if critCount == 0 {
			lintCheck.Earned = 5
		}
		lintCheck.Detail = fmt.Sprintf("Detected %d critical and %d high Compose security findings.", critCount, highCount)
		lintCheck.Remediation = "Run Security Lint in Stacks IDE to eliminate privileged containers or host networking."
	}
	checks = append(checks, lintCheck)

	// 8. Envelope Vault Tenant DEK Initialization (10 pts)
	dekCheck := postureCheck{
		ID: "vault_dek", Title: "Envelope Vault Tenant DEK Isolation", Max: 10,
	}
	var maxKeyVer, secretCnt int
	_ = s.Store.QueryRow(r.Context(), `SELECT COALESCE(MAX(key_version), 0) FROM org_deks WHERE org_id = ?`, orgID).Scan(&maxKeyVer)
	_ = s.Store.QueryRow(r.Context(), `SELECT COUNT(*) FROM secrets WHERE org_id = ?`, orgID).Scan(&secretCnt)
	if maxKeyVer >= 1 || secretCnt == 0 {
		dekCheck.Status = "pass"
		dekCheck.Earned = 10
		if maxKeyVer >= 1 {
			dekCheck.Detail = fmt.Sprintf("Tenant DEK active at key_version v%d (AES-256-GCM envelope encryption).", maxKeyVer)
		} else {
			dekCheck.Detail = "Tenant DEK initializes automatically on first secret write."
		}
	} else {
		dekCheck.Status = "warn"
		dekCheck.Earned = 5
		dekCheck.Detail = "Secrets present without explicit org_deks metadata."
		dekCheck.Remediation = "Use Rotate DEK in Projects & Vault to normalize AES-256-GCM DEK metadata."
	}
	checks = append(checks, dekCheck)

	score, maxScore := 0, 0
	for _, c := range checks {
		score += c.Earned
		maxScore += c.Max
	}
	grade := "F"
	switch {
	case score >= 90:
		grade = "A"
	case score >= 80:
		grade = "B"
	case score >= 70:
		grade = "C"
	case score >= 60:
		grade = "D"
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"org_id":     orgID,
		"score":      score,
		"max_score":  maxScore,
		"grade":      grade,
		"checked_at": now,
		"checks":     checks,
	})
}

func (s *Server) handleDeleteRoleBinding(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	id := r.PathValue("id")
	var bindingUserID, bindingOrgID, bindingRole string
	if err := s.Store.QueryRow(r.Context(),
		`SELECT user_id, org_id, role FROM role_bindings WHERE id = ?`, id,
	).Scan(&bindingUserID, &bindingOrgID, &bindingRole); err != nil {
		writeError(w, http.StatusNotFound, "role binding not found")
		return
	}

	if !claims.IsSuperAdmin {
		if bindingOrgID == "*" || bindingRole == "superadmin" || !s.isOrgAdminOrSuper(r.Context(), claims, bindingOrgID) {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
	}
	if bindingUserID == claims.UserID && bindingRole == "superadmin" {
		writeError(w, http.StatusBadRequest, "cannot revoke your own superadmin binding")
		return
	}

	if _, err := s.Store.Exec(r.Context(), `DELETE FROM role_bindings WHERE id = ?`, id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.Auth.RBAC.Reload(r.Context())
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: bindingOrgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "rbac.binding.delete", ResourceType: "role_binding", ResourceID: id,
		DiffText: fmt.Sprintf("user=%s role=%s org=%s", bindingUserID, bindingRole, bindingOrgID),
	})
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

func (s *Server) handleToggleNotification(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	id := r.PathValue("id")
	var chOrgID, chName string
	if err := s.Store.QueryRow(r.Context(),
		`SELECT org_id, name FROM notification_channels WHERE id = ?`, id,
	).Scan(&chOrgID, &chName); err != nil {
		writeError(w, http.StatusNotFound, "notification channel not found")
		return
	}
	if !s.Auth.RBAC.Enforce(claims, chOrgID, "*", "*", "project/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	enInt := 0
	if req.Enabled {
		enInt = 1
	}
	if _, err := s.Store.Exec(r.Context(), `UPDATE notification_channels SET enabled = ? WHERE id = ?`, enInt, id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: chOrgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "notification.toggle", ResourceType: "notification", ResourceID: id,
		DiffText: fmt.Sprintf("channel=%s enabled=%t", chName, req.Enabled),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"id":      id,
		"org_id":  chOrgID,
		"enabled": req.Enabled,
	})
}

func (s *Server) handleExportOrgSnapshot(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := r.PathValue("id")
	if !s.isOrgAdminOrSuper(r.Context(), claims, orgID) {
		writeError(w, http.StatusForbidden, "org_admin or superadmin required")
		return
	}

	var orgName, orgSlug string
	var maxStacks int
	if err := s.Store.QueryRow(r.Context(),
		`SELECT name, slug, max_stacks FROM organizations WHERE id = ?`, orgID,
	).Scan(&orgName, &orgSlug, &maxStacks); err != nil {
		writeError(w, http.StatusNotFound, "organization not found")
		return
	}

	projects, _ := s.Store.ListProjects(r.Context(), orgID)
	if projects == nil {
		projects = []types.Project{}
	}
	envsOut := []types.Environment{}
	for _, p := range projects {
		if envs, err := s.Store.ListEnvironments(r.Context(), p.ID); err == nil {
			envsOut = append(envsOut, envs...)
		}
	}

	nodesOut := []map[string]any{}
	if nodes, err := s.Store.ListNodes(r.Context(), orgID); err == nil {
		for _, n := range nodes {
			nodesOut = append(nodesOut, map[string]any{
				"id":     n.ID,
				"name":   n.Name,
				"role":   n.Role,
				"status": n.Status,
			})
		}
	}

	endpointsOut := []map[string]any{}
	if eps, err := s.Endpoints.ListEndpoints(r.Context(), endpoints.ListFilter{OrgID: orgID}); err == nil {
		for _, ep := range eps {
			endpointsOut = append(endpointsOut, map[string]any{
				"id":           ep.ID,
				"name":         ep.Name,
				"env_type":     ep.EnvType,
				"connect_mode": ep.ConnectMode,
				"url":          ep.URL,
				"public_url":   ep.PublicURL,
				"group_name":   ep.GroupName,
				"tags":         ep.Tags,
				"status":       ep.Status,
				"node_id":      ep.NodeID,
			})
		}
	}

	// Stacks include compose_yaml ONLY — zero .env secrets!
	stacksOut := []map[string]any{}
	if allStacks, err := s.Store.ListStacks(r.Context(), ""); err == nil {
		for i := range allStacks {
			st := allStacks[i]
			sOrg, _, serr := s.Store.GetEnvironmentScope(r.Context(), st.EnvID)
			if serr != nil || sOrg != orgID {
				continue
			}
			var composeFilename, composeYAML string
			_ = s.Store.QueryRow(r.Context(),
				`SELECT compose_filename, compose_yaml FROM stack_revisions WHERE stack_id = ? ORDER BY revision_num DESC LIMIT 1`, st.ID,
			).Scan(&composeFilename, &composeYAML)
			if strings.TrimSpace(composeYAML) == "" {
				files := s.readStackFilesWithRevisionFallback(r.Context(), &st)
				composeFilename = files.ComposeFilename
				composeYAML = files.ComposeYAML
			}
			if composeFilename == "" {
				composeFilename = "compose.yaml"
			}
			stacksOut = append(stacksOut, map[string]any{
				"id":               st.ID,
				"env_id":           st.EnvID,
				"node_id":          st.NodeID,
				"project_slug":     st.ProjectSlug,
				"name":             st.Name,
				"proxy_driver":     st.ProxyDriver,
				"rollout_strategy": st.RolloutStrategy,
				"status":           st.Status,
				"compose_filename": composeFilename,
				"compose_yaml":     composeYAML,
			})
		}
	}

	proxyRoutesOut := []map[string]any{}
	if rtRows, err := s.Store.Query(r.Context(), `
		SELECT r.id, r.stack_id, r.driver, r.domains_json, r.upstream_addrs_json, r.enable_tls, r.challenge_type, r.dns_provider
		FROM proxy_routes r
		JOIN stacks st ON st.id = r.stack_id
		JOIN environments e ON e.id = st.env_id
		JOIN projects pr ON pr.id = e.project_id
		WHERE pr.org_id = ?`, orgID,
	); err == nil {
		for rtRows.Next() {
			var rid, stackID, drv, domJ, upJ, chal, dnsProv string
			var tlsInt int
			if rtRows.Scan(&rid, &stackID, &drv, &domJ, &upJ, &tlsInt, &chal, &dnsProv) == nil {
				doms := []string{}
				ups := []string{}
				_ = json.Unmarshal([]byte(domJ), &doms)
				_ = json.Unmarshal([]byte(upJ), &ups)
				proxyRoutesOut = append(proxyRoutesOut, map[string]any{
					"id":             rid,
					"stack_id":       stackID,
					"driver":         drv,
					"domains":        doms,
					"upstream_addrs": ups,
					"enable_tls":     tlsInt == 1,
					"challenge_type": chal,
					"dns_provider":   dnsProv,
				})
			}
		}
		_ = rtRows.Close()
	}

	backupConfigsOut := []map[string]any{}
	if bRows, err := s.Store.Query(r.Context(), `
		SELECT bc.id, bc.stack_id, bc.schedule_cron, bc.s3_endpoint, bc.s3_bucket, bc.retention_days, bc.db_type, bc.db_service
		FROM backup_configs bc
		JOIN stacks st ON st.id = bc.stack_id
		JOIN environments e ON e.id = st.env_id
		JOIN projects pr ON pr.id = e.project_id
		WHERE pr.org_id = ?`, orgID,
	); err == nil {
		for bRows.Next() {
			var bid, sid, cron, s3ep, bucket, dbType, dbSvc string
			var retDays int
			if bRows.Scan(&bid, &sid, &cron, &s3ep, &bucket, &retDays, &dbType, &dbSvc) == nil {
				backupConfigsOut = append(backupConfigsOut, map[string]any{
					"id":             bid,
					"stack_id":       sid,
					"schedule_cron":  cron,
					"s3_endpoint":    s3ep,
					"s3_bucket":      bucket,
					"retention_days": retDays,
					"db_type":        dbType,
					"db_service":     dbSvc,
				})
			}
		}
		_ = bRows.Close()
	}

	// Notification channels metadata ONLY — target_url redacted to protect embedded webhook/bot tokens!
	notifOut := []map[string]any{}
	if chs, err := s.Audit.ListChannels(r.Context(), orgID); err == nil {
		for _, ch := range chs {
			notifOut = append(notifOut, map[string]any{
				"id":      ch.ID,
				"kind":    ch.Kind,
				"name":    ch.Name,
				"enabled": ch.Enabled,
			})
		}
	}

	// Secret key inventory metadata ONLY — zero ciphertext/plaintext!
	secretKeysOut := []map[string]any{}
	if sRows, err := s.Store.Query(r.Context(),
		`SELECT scope_type, scope_id, key_name, key_version FROM secrets WHERE org_id = ? ORDER BY scope_type, key_name`, orgID,
	); err == nil {
		for sRows.Next() {
			var stype, sid, kname string
			var kver int
			if sRows.Scan(&stype, &sid, &kname, &kver) == nil {
				secretKeysOut = append(secretKeysOut, map[string]any{
					"scope_type":  stype,
					"scope_id":    sid,
					"key_name":    kname,
					"key_version": kver,
				})
			}
		}
		_ = sRows.Close()
	}

	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="seaport-org-%s-snapshot.json"`, orgSlug))
	writeJSON(w, http.StatusOK, map[string]any{
		"version":     "2.0.0",
		"exported_at": db.NowMillis(),
		"organization": map[string]any{
			"id":         orgID,
			"name":       orgName,
			"slug":       orgSlug,
			"max_stacks": maxStacks,
		},
		"projects":              projects,
		"environments":          envsOut,
		"nodes":                 nodesOut,
		"endpoints":             endpointsOut,
		"stacks":                stacksOut,
		"proxy_routes":          proxyRoutesOut,
		"backup_configs":        backupConfigsOut,
		"notification_channels": notifOut,
		"secret_keys":           secretKeysOut,
	})
}
