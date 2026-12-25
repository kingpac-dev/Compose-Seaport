package api

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/auth"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/queue"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

var composeVarPattern = regexp.MustCompile(`\$\{([A-Z0-9_]+)(?::-([^}]*))?\}`)

func extractComposeTemplateVars(composeYAML string) []types.TemplateVariable {
	matches := composeVarPattern.FindAllStringSubmatch(composeYAML, -1)
	seen := map[string]bool{}
	vars := make([]types.TemplateVariable, 0, len(matches))
	for _, m := range matches {
		name := m[1]
		if seen[name] {
			continue
		}
		seen[name] = true
		defVal := ""
		if len(m) > 2 {
			defVal = m[2]
		}
		vars = append(vars, types.TemplateVariable{
			Name:     name,
			Label:    name,
			Default:  defVal,
			Required: defVal == "",
		})
	}
	return vars
}

func (s *Server) handleListCustomTemplates(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := s.resolveDefaultOrgIDForClaims(r, claims)
	if orgID == "" {
		writeError(w, http.StatusBadRequest, "org_id is required")
		return
	}
	if !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "stack/*", "read") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	rows, err := s.Store.Query(r.Context(),
		`SELECT id, name, description, category, compose_yaml, variables_json
		 FROM custom_templates WHERE org_id = ? ORDER BY updated_at DESC`,
		orgID,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := make([]types.TemplateItem, 0)
	for rows.Next() {
		var it types.TemplateItem
		var varsJSON string
		if err := rows.Scan(&it.ID, &it.Name, &it.Description, &it.Category, &it.ComposeYAML, &varsJSON); err == nil {
			it.Format = "custom"
			_ = json.Unmarshal([]byte(varsJSON), &it.Variables)
			out = append(out, it)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateCustomTemplate(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req struct {
		OrgID       string                   `json:"org_id"`
		Name        string                   `json:"name"`
		Description string                   `json:"description"`
		Category    string                   `json:"category"`
		ComposeYAML string                   `json:"compose_yaml"`
		Variables   []types.TemplateVariable `json:"variables,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	orgID := req.OrgID
	if orgID == "" {
		orgID = s.resolveDefaultOrgIDForClaims(r, claims)
	}
	if orgID == "" {
		writeError(w, http.StatusBadRequest, "org_id is required")
		return
	}
	if !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "stack/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 100 {
		writeError(w, http.StatusBadRequest, "template name must be 1..100 characters")
		return
	}
	if strings.TrimSpace(req.ComposeYAML) == "" {
		writeError(w, http.StatusBadRequest, "compose_yaml is required")
		return
	}
	if err := security.ValidateComposeSecurity(req.ComposeYAML, claims.IsSuperAdmin); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	cat := strings.TrimSpace(req.Category)
	if cat == "" {
		cat = "Custom"
	}
	vars := req.Variables
	if len(vars) == 0 {
		vars = extractComposeTemplateVars(req.ComposeYAML)
	}
	varsJSON, _ := json.Marshal(vars)
	now := db.NowMillis()
	tpl := types.TemplateItem{
		ID:          db.NewID(),
		Format:      "custom",
		Name:        name,
		Description: strings.TrimSpace(req.Description),
		Category:    cat,
		ComposeYAML: req.ComposeYAML,
		Variables:   vars,
	}
	_, err := s.Store.Exec(r.Context(),
		`INSERT INTO custom_templates (id, org_id, name, description, category, compose_yaml, variables_json, created_by, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(org_id, name) DO UPDATE SET
		   description = excluded.description,
		   category = excluded.category,
		   compose_yaml = excluded.compose_yaml,
		   variables_json = excluded.variables_json,
		   updated_at = excluded.updated_at`,
		tpl.ID, orgID, tpl.Name, tpl.Description, tpl.Category, tpl.ComposeYAML, string(varsJSON), claims.Email, now, now,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.Store.QueryRow(r.Context(), `SELECT id FROM custom_templates WHERE org_id = ? AND name = ?`, orgID, tpl.Name).Scan(&tpl.ID)
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: orgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "template.custom.create", ResourceType: "custom_template", ResourceID: tpl.ID,
		DiffText: fmt.Sprintf("name=%s category=%s vars=%d", tpl.Name, tpl.Category, len(tpl.Variables)),
	})
	writeJSON(w, http.StatusCreated, tpl)
}

func (s *Server) handleDeleteCustomTemplate(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	id := r.PathValue("id")
	var orgID, name string
	err := s.Store.QueryRow(r.Context(), `SELECT org_id, name FROM custom_templates WHERE id = ?`, id).Scan(&orgID, &name)
	if err != nil {
		if err == sql.ErrNoRows {
			writeError(w, http.StatusNotFound, "custom template not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "stack/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if _, err := s.Store.Exec(r.Context(), `DELETE FROM custom_templates WHERE id = ?`, id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: orgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "template.custom.delete", ResourceType: "custom_template", ResourceID: id,
		DiffText: fmt.Sprintf("name=%s", name),
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleRetryJob(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	jobID := r.PathValue("id")
	j, err := s.Queue.GetJob(r.Context(), jobID)
	if err != nil {
		writeError(w, http.StatusNotFound, "job not found")
		return
	}
	orgID := s.resolveDefaultOrgIDForClaims(r, claims)
	var payloadMap map[string]any
	_ = json.Unmarshal(j.Payload, &payloadMap)
	if !claims.IsSuperAdmin {
		allowed := false
		stackID, _ := payloadMap["stack_id"].(string)
		if stackID != "" {
			var authOrg string
			allowed, authOrg, _ = s.Auth.RBAC.AuthorizeStack(r.Context(), claims, stackID, "deploy")
			if authOrg != "" {
				orgID = authOrg
			}
		} else if j.ServerPartition != "" {
			if n, nerr := s.Store.GetNode(r.Context(), j.ServerPartition); nerr == nil {
				allowed = s.Auth.RBAC.Enforce(claims, n.OrgID, "*", "*", "node/*", "write")
				orgID = n.OrgID
			}
		}
		if !allowed {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
	}
	if j.State != queue.StateFailed && j.State != queue.StateCancelled {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("only failed or cancelled jobs can be retried (state=%s)", j.State))
		return
	}
	var payloadAny any = payloadMap
	if payloadMap == nil && len(j.Payload) > 0 {
		payloadAny = json.RawMessage(j.Payload)
	}
	retried, err := s.Queue.Enqueue(r.Context(), queue.EnqueueRequest{
		ServerPartition: j.ServerPartition,
		ServiceFIFOKey:  j.ServiceFIFOKey,
		JobType:         j.JobType,
		Payload:         payloadAny,
		MaxAttempts:     j.MaxAttempts,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: orgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "job.retry", ResourceType: "job", ResourceID: retried.ID,
		DiffText: fmt.Sprintf("retried_from=%s type=%s", j.ID, j.JobType),
	})
	writeJSON(w, http.StatusCreated, retried)
}
