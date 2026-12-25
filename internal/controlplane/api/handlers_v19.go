package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/auth"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/queue"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

type stackDriftResult struct {
	StackID             string `json:"stack_id"`
	StackName           string `json:"stack_name"`
	ProjectSlug         string `json:"project_slug"`
	NodeID              string `json:"node_id"`
	Reachable           bool   `json:"reachable"`
	Drifted             bool   `json:"drifted"`
	ComposeDrifted      bool   `json:"compose_drifted"`
	EnvDrifted          bool   `json:"env_drifted"`
	HasRevision         bool   `json:"has_revision"`
	LatestRevisionNum   int    `json:"latest_revision_num"`
	ComposeFilename     string `json:"compose_filename,omitempty"`
	DiskComposeHash     string `json:"disk_compose_hash,omitempty"`
	RevisionComposeHash string `json:"revision_compose_hash,omitempty"`
	DiskComposeYAML     string `json:"disk_compose_yaml,omitempty"`
	RevisionComposeYAML string `json:"revision_compose_yaml,omitempty"`
	Error               string `json:"error,omitempty"`
}

func (s *Server) isOrgAdminOrSuper(ctx context.Context, claims *auth.Claims, orgID string) bool {
	if claims.IsSuperAdmin {
		return true
	}
	bindings, err := s.Store.ListRoleBindings(ctx, claims.UserID)
	if err != nil {
		return false
	}
	for _, b := range bindings {
		if (b.Role == "org_admin" && b.OrgID == orgID && b.ProjectID == "*" && b.EnvID == "*") || (b.Role == "superadmin" && (b.OrgID == "*" || b.OrgID == "")) {
			return true
		}
	}
	return false
}

// inspectStackDrift compares a stack's live host files against its latest stored revision.
// Never returns plaintext .env content — only hashes and boolean drift flags.
func (s *Server) inspectStackDrift(ctx context.Context, st *types.Stack) stackDriftResult {
	out := stackDriftResult{
		StackID:     st.ID,
		StackName:   st.Name,
		ProjectSlug: st.ProjectSlug,
		NodeID:      st.NodeID,
	}

	var diskOut struct {
		Files types.StackFiles `json:"files"`
	}
	if err := s.callAgent(ctx, st.NodeID, "fs.read_stack", map[string]string{
		"project": st.ProjectSlug,
		"stack":   st.Name,
	}, &diskOut); err != nil {
		out.Error = err.Error()
		return out
	}
	if diskOut.Files.ComposeFilename == "" {
		diskOut.Files.ComposeFilename = "compose.yaml"
	}

	var latestRevNum int
	var revFilename, revComposeYAML, sealedEnv string
	hasRev := false
	revDotEnv := ""
	if err := s.Store.QueryRow(ctx,
		`SELECT revision_num, compose_filename, compose_yaml, dot_env_sealed
		 FROM stack_revisions WHERE stack_id = ? ORDER BY revision_num DESC LIMIT 1`,
		st.ID,
	).Scan(&latestRevNum, &revFilename, &revComposeYAML, &sealedEnv); err == nil {
		hasRev = true
		if sealedEnv != "" {
			if plain, oerr := s.Vault.OpenString(sealedEnv); oerr == nil {
				revDotEnv = plain
			}
		}
	}

	diskComposeHash := sha256HexNormalized(diskOut.Files.ComposeYAML)
	revComposeHash := ""
	if hasRev {
		revComposeHash = sha256HexNormalized(revComposeYAML)
	}
	diskEnvHash := sha256HexNormalized(diskOut.Files.DotEnv)
	revEnvHash := sha256HexNormalized(revDotEnv)

	composeDrifted := !hasRev || diskComposeHash != revComposeHash
	envDrifted := (!hasRev && strings.TrimSpace(diskOut.Files.DotEnv) != "") || (hasRev && diskEnvHash != revEnvHash)

	out.Reachable = true
	out.Drifted = composeDrifted || envDrifted
	out.ComposeDrifted = composeDrifted
	out.EnvDrifted = envDrifted
	out.HasRevision = hasRev
	out.LatestRevisionNum = latestRevNum
	out.ComposeFilename = diskOut.Files.ComposeFilename
	out.DiskComposeHash = diskComposeHash
	out.RevisionComposeHash = revComposeHash
	out.DiskComposeYAML = diskOut.Files.ComposeYAML
	out.RevisionComposeYAML = revComposeYAML
	return out
}

func (s *Server) handleBulkStackAction(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req struct {
		StackIDs []string `json:"stack_ids"`
		Action   string   `json:"action"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	switch req.Action {
	case "up", "down", "pull", "restart", "rollout":
	default:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unsupported stack action %q", req.Action))
		return
	}

	seen := map[string]bool{}
	uniqueIDs := make([]string, 0, len(req.StackIDs))
	for _, raw := range req.StackIDs {
		id := strings.TrimSpace(raw)
		if id != "" && !seen[id] {
			seen[id] = true
			uniqueIDs = append(uniqueIDs, id)
		}
	}
	if len(uniqueIDs) < 1 || len(uniqueIDs) > 50 {
		writeError(w, http.StatusBadRequest, "stack_ids must contain between 1 and 50 unique stack IDs")
		return
	}

	type enqueuedItem struct {
		StackID   string `json:"stack_id"`
		StackName string `json:"stack_name"`
		JobID     string `json:"job_id"`
	}
	type skippedItem struct {
		StackID   string `json:"stack_id"`
		StackName string `json:"stack_name,omitempty"`
		Reason    string `json:"reason"`
	}

	enqueued := []enqueuedItem{}
	skipped := []skippedItem{}
	authFailures := 0

	for _, sid := range uniqueIDs {
		ok, orgID, err := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, sid, "deploy")
		if err != nil || !ok {
			authFailures++
			skipped = append(skipped, skippedItem{StackID: sid, Reason: "forbidden or not found"})
			continue
		}
		st, err := s.Store.GetStack(r.Context(), sid)
		if err != nil {
			skipped = append(skipped, skippedItem{StackID: sid, Reason: "stack not found"})
			continue
		}
		if req.Action == "up" || req.Action == "rollout" || req.Action == "pull" {
			if n, nerr := s.Store.GetNode(r.Context(), st.NodeID); nerr == nil && n != nil && n.Status == "maintenance" {
				skipped = append(skipped, skippedItem{
					StackID:   sid,
					StackName: st.Name,
					Reason:    "target node in maintenance mode",
				})
				continue
			}
		}
		job, err := s.Queue.Enqueue(r.Context(), queue.EnqueueRequest{
			ServerPartition: st.NodeID,
			ServiceFIFOKey:  s.stackFIFOKey(r.Context(), st),
			JobType:         "stack_" + req.Action,
			Payload: map[string]string{
				"stack_id": sid,
				"action":   req.Action,
			},
			MaxAttempts: stackActionAttempts(req.Action),
		})
		if err != nil {
			skipped = append(skipped, skippedItem{StackID: sid, StackName: st.Name, Reason: err.Error()})
			continue
		}
		s.getLogBroker("stack:"+sid).Publish("system", fmt.Sprintf("Bulk queued job %s (%s) on node %s", job.ID, req.Action, st.NodeID))
		_ = s.Audit.Record(r.Context(), types.AuditLog{
			OrgID: orgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
			Action: "stack.bulk_" + req.Action, ResourceType: "stack", ResourceID: sid,
		})
		enqueued = append(enqueued, enqueuedItem{StackID: sid, StackName: st.Name, JobID: job.ID})
	}

	if len(enqueued) == 0 && authFailures == len(uniqueIDs) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"action":   req.Action,
		"enqueued": enqueued,
		"skipped":  skipped,
	})
}

func (s *Server) handleFleetDriftSummary(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgFilter := strings.TrimSpace(r.URL.Query().Get("org_id"))
	envFilter := strings.TrimSpace(r.URL.Query().Get("env_id"))

	stacks, err := s.Store.ListStacks(r.Context(), envFilter)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	targets := make([]types.Stack, 0, len(stacks))
	for i := range stacks {
		st := stacks[i]
		if orgFilter != "" {
			stOrgID, _, serr := s.Store.GetEnvironmentScope(r.Context(), st.EnvID)
			if serr != nil || stOrgID != orgFilter {
				continue
			}
		}
		ok, _, aerr := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, st.ID, "read")
		if aerr != nil || !ok {
			continue
		}
		targets = append(targets, st)
	}

	results := make([]stackDriftResult, len(targets))
	if len(targets) > 0 {
		const maxWorkers = 6
		sem := make(chan struct{}, maxWorkers)
		var wg sync.WaitGroup
		for idx := range targets {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				st := targets[i]
				res := s.inspectStackDrift(r.Context(), &st)
				// Strip bulky YAML from fleet summary to keep payload lightweight.
				res.DiskComposeYAML = ""
				res.RevisionComposeYAML = ""
				results[i] = res
			}(idx)
		}
		wg.Wait()
	}

	inSync, drifted, unreachable := 0, 0, 0
	for i := range results {
		if !results[i].Reachable {
			unreachable++
		} else if results[i].Drifted {
			drifted++
		} else {
			inSync++
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"total":       len(results),
		"in_sync":     inSync,
		"drifted":     drifted,
		"unreachable": unreachable,
		"items":       results,
	})
}

func (s *Server) handleDeleteEnv(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	id := r.PathValue("id")
	orgID, _, err := s.Store.GetEnvironmentScope(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "environment not found")
		return
	}
	if !s.isOrgAdminOrSuper(r.Context(), claims, orgID) {
		writeError(w, http.StatusForbidden, "org_admin or superadmin required")
		return
	}
	var stackCount int
	if err := s.Store.QueryRow(r.Context(), `SELECT COUNT(*) FROM stacks WHERE env_id = ?`, id).Scan(&stackCount); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if stackCount > 0 {
		writeError(w, http.StatusConflict, fmt.Sprintf("cannot delete environment with active stacks (%d remaining)", stackCount))
		return
	}
	if _, err := s.Store.Exec(r.Context(), `DELETE FROM environments WHERE id = ?`, id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: orgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "environment.delete", ResourceType: "environment", ResourceID: id,
	})
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	id := r.PathValue("id")
	proj, err := s.Store.GetProject(r.Context(), id)
	if err != nil || proj == nil {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	if !s.isOrgAdminOrSuper(r.Context(), claims, proj.OrgID) {
		writeError(w, http.StatusForbidden, "org_admin or superadmin required")
		return
	}
	var stackCount int
	if err := s.Store.QueryRow(r.Context(),
		`SELECT COUNT(*) FROM stacks st JOIN environments e ON st.env_id = e.id WHERE e.project_id = ?`, id,
	).Scan(&stackCount); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if stackCount > 0 {
		writeError(w, http.StatusConflict, fmt.Sprintf("cannot delete project with active stacks (%d remaining)", stackCount))
		return
	}
	if _, err := s.Store.Exec(r.Context(), `DELETE FROM environments WHERE project_id = ?`, id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if _, err := s.Store.Exec(r.Context(), `DELETE FROM projects WHERE id = ?`, id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: proj.OrgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "project.delete", ResourceType: "project", ResourceID: id,
		DiffText: fmt.Sprintf("deleted=%s", proj.Slug),
	})
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}
