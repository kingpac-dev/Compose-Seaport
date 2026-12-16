package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/auth"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

func (s *Server) handleListAPITokens(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	items, err := s.Auth.ListAPITokens(r.Context(), claims.UserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleCreateAPIToken(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req struct {
		Name          string `json:"name"`
		Scope         string `json:"scope"`
		ExpiresInDays int    `json:"expires_in_days"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	meta, rawToken, err := s.Auth.CreateAPIToken(r.Context(), claims.UserID, req.Name, req.Scope, req.ExpiresInDays)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	orgID := s.resolveDefaultOrgIDForClaims(r, claims)
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: orgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "token.create", ResourceType: "api_token", ResourceID: meta.ID,
		DiffText: fmt.Sprintf("name=%s scope=%s prefix=%s", meta.Name, meta.Scope, meta.TokenPrefix),
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"token_info": meta,
		"token":      rawToken,
	})
}

func (s *Server) handleRevokeAPIToken(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	tokID := r.PathValue("id")
	if err := s.Auth.RevokeAPIToken(r.Context(), tokID, claims.UserID, claims.IsSuperAdmin); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "api token not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	orgID := s.resolveDefaultOrgIDForClaims(r, claims)
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: orgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "token.revoke", ResourceType: "api_token", ResourceID: tokID,
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "revoked"})
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if err := s.Auth.ChangePassword(r.Context(), claims.UserID, req.CurrentPassword, req.NewPassword); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	orgID := s.resolveDefaultOrgIDForClaims(r, claims)
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: orgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "user.password.change", ResourceType: "user", ResourceID: claims.UserID,
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "password updated"})
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	if !claims.IsSuperAdmin {
		writeError(w, http.StatusForbidden, "superadmin required")
		return
	}
	targetID := r.PathValue("id")
	if err := s.Auth.DeleteUser(r.Context(), targetID, claims.UserID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeError(w, http.StatusNotFound, "user not found")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = s.Auth.RBAC.Reload(r.Context())
	orgID := s.resolveDefaultOrgIDForClaims(r, claims)
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: orgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "user.delete", ResourceType: "user", ResourceID: targetID,
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) recordStackRevision(ctx context.Context, stackID, actorEmail, message string, files types.StackFiles) int {
	if stackID == "" {
		return 0
	}
	var maxRev int
	_ = s.Store.QueryRow(ctx, `SELECT COALESCE(MAX(revision_num), 0) FROM stack_revisions WHERE stack_id = ?`, stackID).Scan(&maxRev)
	nextRev := maxRev + 1
	filename := strings.TrimSpace(files.ComposeFilename)
	if filename == "" {
		filename = "compose.yaml"
	}
	var sealedEnv string
	if files.DotEnv != "" {
		s.Vault.Redactor().Add(files.DotEnv)
		if sealed, err := s.Vault.SealString(files.DotEnv); err == nil {
			sealedEnv = sealed
		}
	}
	_, err := s.Store.Exec(ctx,
		`INSERT INTO stack_revisions (id, stack_id, revision_num, actor_email, message, compose_filename, compose_yaml, dot_env_sealed, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		db.NewID(), stackID, nextRev, actorEmail, message, filename, files.ComposeYAML, sealedEnv, db.NowMillis(),
	)
	if err != nil {
		return 0
	}
	if nextRev > 50 {
		_, _ = s.Store.Exec(ctx, `DELETE FROM stack_revisions WHERE stack_id = ? AND revision_num <= ?`, stackID, nextRev-50)
	}
	return nextRev
}

func (s *Server) handleListStackRevisions(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	stackID := r.PathValue("id")
	ok, _, err := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, stackID, "read")
	if err != nil {
		writeError(w, http.StatusNotFound, "stack not found")
		return
	}
	if !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	rows, err := s.Store.Query(r.Context(),
		`SELECT id, stack_id, revision_num, actor_email, message, compose_filename, compose_yaml, dot_env_sealed, created_at
		 FROM stack_revisions WHERE stack_id = ? ORDER BY revision_num DESC LIMIT 50`,
		stackID,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	type revItem struct {
		ID              string `json:"id"`
		StackID         string `json:"stack_id"`
		RevisionNum     int    `json:"revision_num"`
		ActorEmail      string `json:"actor_email"`
		Message         string `json:"message"`
		ComposeFilename string `json:"compose_filename"`
		ComposeYAML     string `json:"compose_yaml"`
		HasDotEnv       bool   `json:"has_dot_env"`
		CreatedAt       int64  `json:"created_at"`
	}
	items := make([]revItem, 0)
	for rows.Next() {
		var it revItem
		var sealedEnv string
		if err := rows.Scan(&it.ID, &it.StackID, &it.RevisionNum, &it.ActorEmail, &it.Message, &it.ComposeFilename, &it.ComposeYAML, &sealedEnv, &it.CreatedAt); err == nil {
			it.HasDotEnv = sealedEnv != ""
			items = append(items, it)
		}
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleRestoreStackRevision(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	stackID := r.PathValue("id")
	revID := r.PathValue("revId")
	ok, orgID, err := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, stackID, "write")
	if err != nil {
		writeError(w, http.StatusNotFound, "stack not found")
		return
	}
	if !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	st, err := s.Store.GetStack(r.Context(), stackID)
	if err != nil {
		writeError(w, http.StatusNotFound, "stack not found")
		return
	}

	var revNum int
	var filename, composeYAML, sealedEnv string
	err = s.Store.QueryRow(r.Context(),
		`SELECT revision_num, compose_filename, compose_yaml, dot_env_sealed FROM stack_revisions WHERE id = ? AND stack_id = ?`,
		revID, stackID,
	).Scan(&revNum, &filename, &composeYAML, &sealedEnv)
	if err != nil {
		writeError(w, http.StatusNotFound, "revision not found")
		return
	}
	if err := security.ValidateComposeSecurity(composeYAML, claims.IsSuperAdmin); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	var dotEnv string
	if sealedEnv != "" {
		plain, oerr := s.Vault.OpenString(sealedEnv)
		if oerr != nil {
			writeError(w, http.StatusInternalServerError, "failed to decrypt revision .env")
			return
		}
		dotEnv = plain
	}
	files := types.StackFiles{
		ComposeFilename: filename,
		ComposeYAML:     composeYAML,
		DotEnv:          dotEnv,
	}
	diskPath, err := s.WriteStackFiles(r.Context(), st.NodeID, st.ProjectSlug, st.Name, files)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	st.DiskPath = diskPath
	_ = s.Store.UpsertStack(r.Context(), st)
	newRev := s.recordStackRevision(r.Context(), st.ID, claims.Email, fmt.Sprintf("Restored from revision #%d", revNum), files)
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: orgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "stack.revision.restore", ResourceType: "stack", ResourceID: st.ID,
		DiffText: fmt.Sprintf("restored_from=#%d new_revision=#%d", revNum, newRev),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"status":       "restored",
		"restored_num": revNum,
		"revision_num": newRev,
	})
}

func (s *Server) handleTestNotification(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := r.URL.Query().Get("org_id")
	if orgID == "" {
		orgID = s.resolveDefaultOrgIDForClaims(r, claims)
	}
	if !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "project/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if err := s.Audit.TestChannel(r.Context(), orgID, r.PathValue("id")); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "delivered"})
}
