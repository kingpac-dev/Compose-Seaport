package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"net/http"
	"strings"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/audit"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/auth"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

func sha256HexNormalized(raw string) string {
	norm := strings.ReplaceAll(raw, "\r\n", "\n")
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:])
}

func isValidComposeFilename(name string) bool {
	switch name {
	case "compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml":
		return true
	default:
		return false
	}
}

func (s *Server) handleImportStackBundle(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req struct {
		TargetEnvID     string `json:"target_env_id"`
		TargetNodeID    string `json:"target_node_id"`
		ProjectSlug     string `json:"project_slug"`
		NewName         string `json:"new_name"`
		StackName       string `json:"stack_name"`
		ComposeFilename string `json:"compose_filename"`
		ComposeYAML     string `json:"compose_yaml"`
		DotEnv          string `json:"dot_env"`
		ImportDotEnv    bool   `json:"import_dot_env"`
		ProxyDriver     string `json:"proxy_driver"`
		RolloutStrategy string `json:"rollout_strategy"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}

	targetEnvID := strings.TrimSpace(req.TargetEnvID)
	if targetEnvID == "" {
		writeError(w, http.StatusBadRequest, "target_env_id is required")
		return
	}
	targetNodeID := strings.TrimSpace(req.TargetNodeID)
	if targetNodeID == "" {
		targetNodeID = "local-node"
	}
	stackName := strings.TrimSpace(req.NewName)
	if stackName == "" {
		stackName = strings.TrimSpace(req.StackName)
	}
	if err := security.ValidateName("stack", stackName); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	composeFilename := strings.TrimSpace(req.ComposeFilename)
	if composeFilename == "" {
		composeFilename = "compose.yaml"
	}
	if !isValidComposeFilename(composeFilename) {
		writeError(w, http.StatusBadRequest, "invalid compose_filename: must be compose.yaml, compose.yml, docker-compose.yaml, or docker-compose.yml")
		return
	}
	if strings.TrimSpace(req.ComposeYAML) == "" {
		writeError(w, http.StatusBadRequest, "compose_yaml is required")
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
	if err := s.Org.CheckStackQuota(r.Context(), targetOrgID); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	if err := s.verifyNodeBelongsToOrg(r.Context(), targetOrgID, targetNodeID, claims.IsSuperAdmin); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	if n, nerr := s.Store.GetNode(r.Context(), targetNodeID); nerr == nil && n != nil && n.Status == "maintenance" {
		writeError(w, http.StatusConflict, "target node is in maintenance mode; resume node before importing")
		return
	}

	projectSlug := strings.TrimSpace(req.ProjectSlug)
	if projectSlug == "" {
		if p, perr := s.Store.GetProject(r.Context(), targetProjID); perr == nil && p != nil && strings.TrimSpace(p.Slug) != "" {
			projectSlug = p.Slug
		} else {
			projectSlug = "default"
		}
	}
	if err := security.ValidateName("project", projectSlug); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if existingStacks, lerr := s.Store.ListStacks(r.Context(), ""); lerr == nil {
		for _, ex := range existingStacks {
			if ex.NodeID == targetNodeID && strings.EqualFold(ex.Name, stackName) {
				writeError(w, http.StatusConflict, fmt.Sprintf("stack %q already exists on node %s", stackName, targetNodeID))
				return
			}
		}
	}
	if err := security.ValidateComposeSecurity(req.ComposeYAML, claims.IsSuperAdmin); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}

	proxyDriver := strings.TrimSpace(req.ProxyDriver)
	if proxyDriver == "" {
		proxyDriver = "caddy"
	}
	rolloutStrategy := strings.TrimSpace(req.RolloutStrategy)
	if rolloutStrategy == "" {
		rolloutStrategy = "zero_downtime"
	}

	files := types.StackFiles{
		ComposeFilename: composeFilename,
		ComposeYAML:     req.ComposeYAML,
	}
	if req.ImportDotEnv {
		files.DotEnv = req.DotEnv
	}

	diskPath, err := s.WriteStackFiles(r.Context(), targetNodeID, projectSlug, stackName, files)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	st := &types.Stack{
		ID:              db.NewID(),
		EnvID:           targetEnvID,
		NodeID:          targetNodeID,
		Name:            stackName,
		ProjectSlug:     projectSlug,
		DiskPath:        diskPath,
		ProxyDriver:     proxyDriver,
		RolloutStrategy: rolloutStrategy,
		Status:          "saved",
	}
	if err := s.Store.UpsertStack(r.Context(), st); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.recordStackRevision(r.Context(), st.ID, claims.Email, "Imported from portable stack bundle", files)
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: targetOrgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "stack.import", ResourceType: "stack", ResourceID: st.ID,
		DiffText: fmt.Sprintf("imported=%s/%s (env=%s, import_env=%t)", projectSlug, stackName, targetEnvID, req.ImportDotEnv),
	})
	writeJSON(w, http.StatusCreated, st)
}

func (s *Server) handleCheckStackDrift(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	id := r.PathValue("id")
	ok, _, err := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, id, "read")
	if err != nil {
		writeError(w, http.StatusNotFound, "stack not found")
		return
	}
	if !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	st, err := s.Store.GetStack(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "stack not found")
		return
	}

	res := s.inspectStackDrift(r.Context(), st)
	if !res.Reachable {
		writeJSON(w, http.StatusOK, map[string]any{
			"reachable": false,
			"drifted":   false,
			"error":     res.Error,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"reachable":             true,
		"drifted":               res.Drifted,
		"compose_drifted":       res.ComposeDrifted,
		"env_drifted":           res.EnvDrifted,
		"has_revision":          res.HasRevision,
		"latest_revision_num":   res.LatestRevisionNum,
		"compose_filename":      res.ComposeFilename,
		"disk_compose_hash":     res.DiskComposeHash,
		"revision_compose_hash": res.RevisionComposeHash,
		"disk_compose_yaml":     res.DiskComposeYAML,
		"revision_compose_yaml": res.RevisionComposeYAML,
	})
}

func (s *Server) handleSyncStackFromDisk(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	id := r.PathValue("id")
	ok, orgID, err := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, id, "write")
	if err != nil {
		writeError(w, http.StatusNotFound, "stack not found")
		return
	}
	if !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	st, err := s.Store.GetStack(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "stack not found")
		return
	}

	var diskOut struct {
		Files types.StackFiles `json:"files"`
	}
	if err := s.callAgent(r.Context(), st.NodeID, "fs.read_stack", map[string]string{
		"project": st.ProjectSlug,
		"stack":   st.Name,
	}, &diskOut); err != nil {
		writeError(w, http.StatusBadGateway, fmt.Sprintf("agent read failed: %v", err))
		return
	}
	if strings.TrimSpace(diskOut.Files.ComposeYAML) == "" {
		writeError(w, http.StatusBadRequest, "stack compose file on disk is empty")
		return
	}
	if diskOut.Files.ComposeFilename == "" {
		diskOut.Files.ComposeFilename = "compose.yaml"
	}
	if err := security.ValidateComposeSecurity(diskOut.Files.ComposeYAML, claims.IsSuperAdmin); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}

	var prevYAML string
	_ = s.Store.QueryRow(r.Context(),
		`SELECT compose_yaml FROM stack_revisions WHERE stack_id = ? ORDER BY revision_num DESC LIMIT 1`,
		st.ID,
	).Scan(&prevYAML)

	s.recordStackRevision(r.Context(), st.ID, claims.Email, "Synced external CLI disk edits", diskOut.Files)
	var newRevNum int
	_ = s.Store.QueryRow(r.Context(),
		`SELECT COALESCE(MAX(revision_num), 0) FROM stack_revisions WHERE stack_id = ?`,
		st.ID,
	).Scan(&newRevNum)

	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: orgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "stack.sync_disk", ResourceType: "stack", ResourceID: st.ID,
		DiffText: s.Vault.Redactor().Redact(audit.ComputeLineDiff(prevYAML, diskOut.Files.ComposeYAML)),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"synced":           true,
		"revision_num":     newRevNum,
		"compose_filename": diskOut.Files.ComposeFilename,
	})
}

func (s *Server) buildOrgQuotaSnapshot(ctx context.Context, orgID string) (map[string]any, error) {
	var id, name, slug string
	var maxStacks int
	if err := s.Store.QueryRow(ctx,
		`SELECT id, name, slug, max_stacks FROM organizations WHERE id = ?`, orgID,
	).Scan(&id, &name, &slug, &maxStacks); err != nil {
		return nil, err
	}

	countFor := func(q string, arg string) int {
		var n int
		_ = s.Store.QueryRow(ctx, q, arg).Scan(&n)
		return n
	}

	currentStacks := countFor(
		`SELECT COUNT(*) FROM stacks st
		 JOIN environments e ON st.env_id = e.id
		 JOIN projects p ON e.project_id = p.id
		 WHERE p.org_id = ?`, orgID,
	)
	utilizationPct := 0.0
	if maxStacks > 0 {
		utilizationPct = math.Round((float64(currentStacks)/float64(maxStacks))*1000) / 10
	}

	return map[string]any{
		"org_id":          id,
		"org_name":        name,
		"org_slug":        slug,
		"max_stacks":      maxStacks,
		"current_stacks":  currentStacks,
		"utilization_pct": utilizationPct,
		"projects":        countFor(`SELECT COUNT(*) FROM projects WHERE org_id = ?`, orgID),
		"environments": countFor(
			`SELECT COUNT(*) FROM environments e JOIN projects p ON e.project_id = p.id WHERE p.org_id = ?`, orgID,
		),
		"nodes":     countFor(`SELECT COUNT(*) FROM nodes WHERE org_id = ?`, orgID),
		"endpoints": countFor(`SELECT COUNT(*) FROM endpoints WHERE org_id = ?`, orgID),
		"secrets":   countFor(`SELECT COUNT(*) FROM secrets WHERE org_id = ?`, orgID),
	}, nil
}

func (s *Server) handleGetOrgQuotas(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := r.PathValue("id")
	if !claims.IsSuperAdmin && !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "stack/*", "read") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	snap, err := s.buildOrgQuotaSnapshot(r.Context(), orgID)
	if err != nil {
		writeError(w, http.StatusNotFound, "organization not found")
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleUpdateOrgQuotas(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := r.PathValue("id")
	if !s.isOrgAdminOrSuper(r.Context(), claims, orgID) {
		writeError(w, http.StatusForbidden, "org_admin or superadmin required")
		return
	}

	var req struct {
		MaxStacks int `json:"max_stacks"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.MaxStacks < 1 || req.MaxStacks > 10000 {
		writeError(w, http.StatusBadRequest, "max_stacks must be between 1 and 10000")
		return
	}

	res, err := s.Store.Exec(r.Context(), `UPDATE organizations SET max_stacks = ? WHERE id = ?`, req.MaxStacks, orgID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if rows, rerr := res.RowsAffected(); rerr == nil && rows == 0 {
		writeError(w, http.StatusNotFound, "organization not found")
		return
	}

	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: orgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "org.quota.update", ResourceType: "organization", ResourceID: orgID,
		DiffText: fmt.Sprintf("max_stacks=%d", req.MaxStacks),
	})
	snap, err := s.buildOrgQuotaSnapshot(r.Context(), orgID)
	if err != nil {
		writeError(w, http.StatusNotFound, "organization not found")
		return
	}
	writeJSON(w, http.StatusOK, snap)
}
