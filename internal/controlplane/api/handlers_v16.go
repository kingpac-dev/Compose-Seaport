package api

import (
	"fmt"
	"net/http"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/auth"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

func (s *Server) handleRotateOrgDEK(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := r.URL.Query().Get("org_id")
	if orgID == "" {
		orgID = s.resolveDefaultOrgIDForClaims(r, claims)
	}
	if orgID == "" {
		writeError(w, http.StatusBadRequest, "org_id is required")
		return
	}
	if !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "secret/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	newVer, count, err := s.Vault.RotateOrgDEK(r.Context(), orgID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: orgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "vault.dek.rotate", ResourceType: "org_dek", ResourceID: orgID,
		DiffText: fmt.Sprintf("key_version=%d rotated_secrets=%d", newVer, count),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"org_id":          orgID,
		"key_version":     newVer,
		"rotated_secrets": count,
	})
}

func (s *Server) handleNodeMaintenance(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	nodeID := r.PathValue("id")
	n, err := s.Store.GetNode(r.Context(), nodeID)
	if err != nil || n == nil {
		writeError(w, http.StatusNotFound, "node not found")
		return
	}
	if !claims.IsSuperAdmin && !s.Auth.RBAC.Enforce(claims, n.OrgID, "*", "*", "node/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	var req struct {
		Maintenance bool `json:"maintenance"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	var nextStatus string
	if req.Maintenance {
		nextStatus = "maintenance"
		if _, err := s.Store.Exec(r.Context(),
			`INSERT INTO node_maintenance (node_id, updated_at) VALUES (?, ?)
			 ON CONFLICT(node_id) DO UPDATE SET updated_at = excluded.updated_at`,
			nodeID, db.NowMillis(),
		); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
	} else {
		if _, err := s.Store.Exec(r.Context(), `DELETE FROM node_maintenance WHERE node_id = ?`, nodeID); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		nextStatus = "offline"
		if nodeID == "local-node" || (s.Hub != nil && s.Hub.IsConnected(nodeID)) {
			nextStatus = "online"
		}
		_, _ = s.Store.Exec(r.Context(), `UPDATE nodes SET status = ? WHERE id = ?`, nextStatus, nodeID)
	}
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: n.OrgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "node.maintenance", ResourceType: "node", ResourceID: nodeID,
		DiffText: fmt.Sprintf("status=%s", nextStatus),
	})
	writeJSON(w, http.StatusOK, map[string]string{"node_id": nodeID, "status": nextStatus})
}

func (s *Server) handleDeleteNode(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	nodeID := r.PathValue("id")
	if nodeID == "local-node" {
		writeError(w, http.StatusBadRequest, "cannot delete built-in local-node")
		return
	}
	n, err := s.Store.GetNode(r.Context(), nodeID)
	if err != nil || n == nil {
		writeError(w, http.StatusNotFound, "node not found")
		return
	}
	if !claims.IsSuperAdmin && !s.Auth.RBAC.Enforce(claims, n.OrgID, "*", "*", "node/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	var stackCount int
	if err := s.Store.QueryRow(r.Context(), `SELECT COUNT(*) FROM stacks WHERE node_id = ?`, nodeID).Scan(&stackCount); err == nil && stackCount > 0 {
		writeError(w, http.StatusConflict, fmt.Sprintf("node still owns %d managed stack(s); reassign or delete stacks first", stackCount))
		return
	}
	_, _ = s.Store.Exec(r.Context(), `DELETE FROM telemetry_samples WHERE node_id = ?`, nodeID)
	if _, err := s.Store.Exec(r.Context(), `DELETE FROM nodes WHERE id = ?`, nodeID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: n.OrgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "node.delete", ResourceType: "node", ResourceID: nodeID,
		DiffText: fmt.Sprintf("name=%s", n.Name),
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}
