package api

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"runtime"
	"strings"
	"time"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/auth"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/gitops"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

func (s *Server) readStackFilesWithRevisionFallback(ctx context.Context, st *types.Stack) types.StackFiles {
	var out struct {
		Files types.StackFiles `json:"files"`
	}
	if err := s.callAgent(ctx, st.NodeID, "fs.read_stack", map[string]string{"project": st.ProjectSlug, "stack": st.Name}, &out); err == nil && out.Files.ComposeYAML != "" {
		if out.Files.ComposeFilename == "" {
			out.Files.ComposeFilename = "compose.yaml"
		}
		return out.Files
	}
	var filename, composeYAML, sealedEnv string
	if err := s.Store.QueryRow(ctx,
		`SELECT compose_filename, compose_yaml, dot_env_sealed FROM stack_revisions WHERE stack_id = ? ORDER BY revision_num DESC LIMIT 1`,
		st.ID,
	).Scan(&filename, &composeYAML, &sealedEnv); err == nil && composeYAML != "" {
		var dotEnv string
		if sealedEnv != "" {
			if plain, oerr := s.Vault.OpenString(sealedEnv); oerr == nil {
				dotEnv = plain
			}
		}
		if filename == "" {
			filename = "compose.yaml"
		}
		return types.StackFiles{
			ComposeFilename: filename,
			ComposeYAML:     composeYAML,
			DotEnv:          dotEnv,
		}
	}
	return types.StackFiles{ComposeFilename: "compose.yaml"}
}

func (s *Server) handleCloneStack(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	srcID := r.PathValue("id")
	okRead, _, err := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, srcID, "read")
	if err != nil {
		writeError(w, http.StatusNotFound, "source stack not found")
		return
	}
	if !okRead {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	src, err := s.Store.GetStack(r.Context(), srcID)
	if err != nil {
		writeError(w, http.StatusNotFound, "source stack not found")
		return
	}

	var req struct {
		TargetEnvID       string `json:"target_env_id"`
		TargetNodeID      string `json:"target_node_id"`
		TargetProjectSlug string `json:"target_project_slug"`
		NewName           string `json:"new_name"`
		IncludeDotEnv     bool   `json:"include_dot_env"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	targetEnvID := strings.TrimSpace(req.TargetEnvID)
	if targetEnvID == "" {
		targetEnvID = src.EnvID
	}
	targetNodeID := strings.TrimSpace(req.TargetNodeID)
	if targetNodeID == "" {
		targetNodeID = src.NodeID
	}
	targetProjectSlug := strings.TrimSpace(req.TargetProjectSlug)
	if targetProjectSlug == "" {
		targetProjectSlug = src.ProjectSlug
	}
	newName := strings.TrimSpace(req.NewName)
	if err := security.ValidateName("project", targetProjectSlug); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := security.ValidateName("stack", newName); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	targetOrgID, targetProjID, err := s.Store.GetEnvironmentScope(r.Context(), targetEnvID)
	if err != nil {
		writeError(w, http.StatusNotFound, "target environment not found")
		return
	}
	if !s.Auth.RBAC.Enforce(claims, targetOrgID, targetProjID, targetEnvID, "stack/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	// A clone of an administrators-only stack keeps that restriction.
	srcAdminOnly, err := s.Store.IsStackAdminOnly(r.Context(), srcID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if srcAdminOnly && !s.Auth.RBAC.CanAdministerStacks(claims, targetOrgID, targetProjID, targetEnvID) {
		writeError(w, http.StatusForbidden, "cloning an administrators-only stack requires an administrator role in the target environment")
		return
	}
	if err := s.Org.CheckStackQuota(r.Context(), targetOrgID); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	if err := s.verifyNodeBelongsToOrg(r.Context(), targetOrgID, targetNodeID, claims.IsSuperAdmin); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	if n, nerr := s.Store.GetNode(r.Context(), targetNodeID); nerr == nil && n != nil && n.Status == "maintenance" {
		writeError(w, http.StatusConflict, "target node is in maintenance mode; resume node before cloning")
		return
	}
	if existingStacks, lerr := s.Store.ListStacks(r.Context(), ""); lerr == nil {
		for _, ex := range existingStacks {
			if ex.NodeID == targetNodeID && strings.EqualFold(ex.Name, newName) {
				writeError(w, http.StatusConflict, fmt.Sprintf("stack %q already exists on node %s", newName, targetNodeID))
				return
			}
		}
	}

	files := s.readStackFilesWithRevisionFallback(r.Context(), src)
	if strings.TrimSpace(files.ComposeYAML) == "" {
		writeError(w, http.StatusBadRequest, "source stack compose file is empty or unreachable")
		return
	}
	// Only copy plaintext .env secrets when requested AND caller has write permission on source stack.
	if req.IncludeDotEnv {
		canWriteSrc, _, _ := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, srcID, "write")
		if !canWriteSrc {
			writeError(w, http.StatusForbidden, "write permission on source stack required to copy .env secrets")
			return
		}
	} else {
		files.DotEnv = ""
	}
	if err := security.ValidateComposeSecurity(files.ComposeYAML, claims.IsSuperAdmin); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}

	diskPath, err := s.WriteStackFiles(r.Context(), targetNodeID, targetProjectSlug, newName, files)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	cloned := &types.Stack{
		ID:              db.NewID(),
		EnvID:           targetEnvID,
		NodeID:          targetNodeID,
		Name:            newName,
		ProjectSlug:     targetProjectSlug,
		DiskPath:        diskPath,
		ProxyDriver:     src.ProxyDriver,
		RolloutStrategy: src.RolloutStrategy,
		Status:          "saved",
	}
	if err := s.Store.UpsertStack(r.Context(), cloned); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if srcAdminOnly {
		cfg := &gitops.StackBuildConfig{StackID: cloned.ID, AccessMode: "administrators"}
		if err := s.GitOps.UpsertStackBuildConfig(r.Context(), cfg, "", s.Vault); err != nil {
			_ = s.Store.DeleteStackRecord(r.Context(), cloned.ID)
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("save stack access mode: %v", err))
			return
		}
	}
	s.recordStackRevision(r.Context(), cloned.ID, claims.Email, fmt.Sprintf("Promoted/cloned from %s/%s", src.ProjectSlug, src.Name), files)
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: targetOrgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "stack.clone", ResourceType: "stack", ResourceID: cloned.ID,
		DiffText: fmt.Sprintf("source=%s/%s -> target=%s/%s (env=%s, include_env=%t)", src.ProjectSlug, src.Name, targetProjectSlug, newName, targetEnvID, req.IncludeDotEnv),
	})
	writeJSON(w, http.StatusCreated, cloned)
}

func (s *Server) handleExportStack(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	id := r.PathValue("id")
	okRead, _, err := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, id, "read")
	if err != nil {
		writeError(w, http.StatusNotFound, "stack not found")
		return
	}
	if !okRead {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	includeEnv := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("include_env")), "true")
	if includeEnv {
		if claims.TokenScope == "read_only" {
			writeError(w, http.StatusForbidden, "token scope read_only cannot export .env secrets")
			return
		}
		okWrite, _, _ := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, id, "write")
		if !okWrite {
			writeError(w, http.StatusForbidden, "write permission required to export .env secrets")
			return
		}
	}
	st, err := s.Store.GetStack(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "stack not found")
		return
	}
	files := s.readStackFilesWithRevisionFallback(r.Context(), st)
	if !includeEnv {
		files.DotEnv = ""
	}
	bundle := map[string]any{
		"version":          "2.0.0",
		"stack_name":       st.Name,
		"project_slug":     st.ProjectSlug,
		"proxy_driver":     st.ProxyDriver,
		"rollout_strategy": st.RolloutStrategy,
		"compose_filename": files.ComposeFilename,
		"compose_yaml":     files.ComposeYAML,
	}
	if includeEnv {
		bundle["dot_env"] = files.DotEnv
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="stack-%s.json"`, st.Name))
	writeJSON(w, http.StatusOK, bundle)
}

func (s *Server) handleSystemStatus(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	isGlobalAdmin := claims.IsSuperAdmin
	allowedOrgs := []string{}
	seenOrgs := map[string]bool{}
	if !isGlobalAdmin {
		if bindings, err := s.Store.ListRoleBindings(r.Context(), claims.UserID); err == nil {
			for _, b := range bindings {
				if b.Role == "superadmin" && (b.OrgID == "*" || b.OrgID == "") {
					isGlobalAdmin = true
					break
				}
				if b.Role == "org_admin" && b.ProjectID == "*" && b.EnvID == "*" && b.OrgID != "" && b.OrgID != "*" {
					if !seenOrgs[b.OrgID] {
						seenOrgs[b.OrgID] = true
						allowedOrgs = append(allowedOrgs, b.OrgID)
					}
				}
			}
		}
	}
	if !isGlobalAdmin && len(allowedOrgs) == 0 {
		writeError(w, http.StatusForbidden, "org_admin or superadmin required")
		return
	}

	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	queryCount := func(table string) int {
		var n int
		_ = s.Store.QueryRow(r.Context(), "SELECT COUNT(*) FROM "+table).Scan(&n)
		return n
	}
	queryOrgCount := func(queryFmt string) int {
		if len(allowedOrgs) == 0 {
			return 0
		}
		placeholders := strings.Repeat("?,", len(allowedOrgs))
		placeholders = strings.TrimSuffix(placeholders, ",")
		args := make([]any, len(allowedOrgs))
		for i, oid := range allowedOrgs {
			args[i] = oid
		}
		var n int
		_ = s.Store.QueryRow(r.Context(), fmt.Sprintf(queryFmt, placeholders), args...).Scan(&n)
		return n
	}

	counts := map[string]int{}
	if isGlobalAdmin {
		counts = map[string]int{
			"orgs":             queryCount("organizations"),
			"users":            queryCount("users"),
			"nodes":            queryCount("nodes"),
			"stacks":           queryCount("stacks"),
			"endpoints":        queryCount("endpoints"),
			"api_tokens":       queryCount("api_tokens"),
			"custom_templates": queryCount("custom_templates"),
		}
	} else {
		counts = map[string]int{
			"orgs":             len(allowedOrgs),
			"users":            queryOrgCount("SELECT COUNT(DISTINCT user_id) FROM role_bindings WHERE org_id IN (%s)"),
			"nodes":            queryOrgCount("SELECT COUNT(*) FROM nodes WHERE org_id IN (%s)"),
			"stacks":           queryOrgCount("SELECT COUNT(*) FROM stacks st JOIN environments e ON e.id = st.env_id JOIN projects p ON p.id = e.project_id WHERE p.org_id IN (%s)"),
			"endpoints":        queryOrgCount("SELECT COUNT(*) FROM endpoints WHERE org_id IN (%s)"),
			"api_tokens":       queryOrgCount("SELECT COUNT(DISTINCT t.id) FROM api_tokens t JOIN role_bindings rb ON rb.user_id = t.user_id WHERE rb.org_id IN (%s)"),
			"custom_templates": queryOrgCount("SELECT COUNT(*) FROM custom_templates WHERE org_id IN (%s)"),
		}
	}

	connectedAgents := 0
	if s.Hub != nil {
		connectedAgents = s.Hub.ConnectedCount()
	}
	uptimeSec := int64(0)
	if !s.startedAt.IsZero() {
		uptimeSec = int64(time.Since(s.startedAt).Seconds())
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":          "2.0.0",
		"go_version":       runtime.Version(),
		"os":               runtime.GOOS,
		"arch":             runtime.GOARCH,
		"num_cpu":          runtime.NumCPU(),
		"goroutines":       runtime.NumGoroutine(),
		"heap_alloc_mb":    math.Round(float64(ms.HeapAlloc)/(1024*1024)*100) / 100,
		"sys_memory_mb":    math.Round(float64(ms.Sys)/(1024*1024)*100) / 100,
		"uptime_sec":       uptimeSec,
		"db_driver":        s.Cfg.DBDriver,
		"stacks_dir":       s.Cfg.StacksDir,
		"kek_configured":   s.Cfg.KEKConfigured,
		"connected_agents": connectedAgents,
		"counts":           counts,
	})
}
