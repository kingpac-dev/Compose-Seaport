package api

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/auth"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/endpoints"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

func (s *Server) resolveDefaultOrgID(r *http.Request) string {
	if oid := strings.TrimSpace(r.URL.Query().Get("org_id")); oid != "" {
		return oid
	}
	orgs, err := s.Store.ListOrganizations(r.Context())
	if err == nil && len(orgs) > 0 {
		return orgs[0].ID
	}
	return ""
}

func (s *Server) handleListEndpoints(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := s.resolveDefaultOrgIDForClaims(r, claims)
	q := r.URL.Query()
	items, err := s.Endpoints.ListEndpoints(r.Context(), endpoints.ListFilter{
		OrgID:   orgID,
		Search:  q.Get("search"),
		GroupID: q.Get("group_id"),
		EnvType: q.Get("env_type"),
		Source:  q.Get("source"),
		Tag:     q.Get("tag"),
		SortBy:  q.Get("sort_by"),
		SortDir: q.Get("sort_dir"),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	visible := make([]types.Endpoint, 0, len(items))
	for _, ep := range items {
		if _, ok, _ := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, ep.ID, "read"); ok {
			visible = append(visible, ep)
		}
	}
	writeJSON(w, http.StatusOK, visible)
}

func (s *Server) handleGetEndpoint(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, r.PathValue("id"), "read")
	if endpoints.ParseErrIsNotFound(err) {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	writeJSON(w, http.StatusOK, ep)
}

func (s *Server) handleCreateEndpoint(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req endpoints.CreateEndpointRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	req.OrgID = strings.TrimSpace(req.OrgID)
	if req.OrgID == "" {
		req.OrgID = s.resolveDefaultOrgIDForClaims(r, claims)
	}
	if !s.Auth.RBAC.Enforce(claims, req.OrgID, "*", "*", "endpoint/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if strings.TrimSpace(req.NodeID) != "" {
		if err := s.verifyNodeBelongsToOrg(r.Context(), req.OrgID, strings.TrimSpace(req.NodeID), claims.IsSuperAdmin); err != nil {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
	}
	req.IsSuperAdmin = claims.IsSuperAdmin
	req.EnforceSocketAdmin = true
	res, err := s.Endpoints.CreateEndpoint(r.Context(), req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: req.OrgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "endpoint.create", ResourceType: "endpoint", ResourceID: res.Endpoint.ID,
		DiffText: fmt.Sprintf("name=%s type=%s url=%s", res.Endpoint.Name, res.Endpoint.EnvType, res.Endpoint.URL),
	})
	writeJSON(w, http.StatusCreated, res)
}

func (s *Server) handleUpdateEndpoint(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, r.PathValue("id"), "admin")
	if endpoints.ParseErrIsNotFound(err) {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	var req endpoints.UpdateEndpointRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	req.IsSuperAdmin = claims.IsSuperAdmin
	req.EnforceSocketAdmin = true
	updated, err := s.Endpoints.UpdateEndpoint(r.Context(), ep.OrgID, ep.ID, req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: ep.OrgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "endpoint.update", ResourceType: "endpoint", ResourceID: ep.ID,
		DiffText: fmt.Sprintf("name=%s group=%s url=%s", updated.Name, updated.GroupName, updated.URL),
	})
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleDeleteEndpoint(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, r.PathValue("id"), "admin")
	if endpoints.ParseErrIsNotFound(err) {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	deleteRemote := r.URL.Query().Get("delete_on_portainer") == "true"
	if err := s.Endpoints.DeleteEndpoint(r.Context(), ep.OrgID, ep.ID, deleteRemote); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: ep.OrgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "endpoint.delete", ResourceType: "endpoint", ResourceID: ep.ID,
		DiffText: fmt.Sprintf("name=%s remote=%v", ep.Name, deleteRemote),
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleBulkDeleteEndpoints(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req struct {
		OrgID             string   `json:"org_id"`
		IDs               []string `json:"ids"`
		DeleteOnPortainer bool     `json:"delete_on_portainer"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if len(req.IDs) == 0 {
		writeJSON(w, http.StatusOK, map[string]int{"deleted": 0})
		return
	}
	allowedIDs := make([]string, 0, len(req.IDs))
	for _, id := range req.IDs {
		if ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, id, "admin"); err == nil && ok {
			if req.OrgID == "" || ep.OrgID == req.OrgID {
				allowedIDs = append(allowedIDs, id)
			}
		}
	}
	if len(allowedIDs) == 0 {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	count, err := s.Endpoints.BulkDeleteEndpoints(r.Context(), req.OrgID, allowedIDs, req.DeleteOnPortainer)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"deleted": count})
}

func (s *Server) handlePingEndpoint(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, r.PathValue("id"), "read")
	if endpoints.ParseErrIsNotFound(err) {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	refreshed, err := s.Endpoints.PingAndRefresh(r.Context(), ep.ID)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, refreshed)
}

func (s *Server) handlePingAllEndpoints(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := s.resolveDefaultOrgIDForClaims(r, claims)
	if orgID == "" || (!claims.IsSuperAdmin && !s.Auth.RBAC.HasAnyOrgRole(r.Context(), claims, orgID)) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	items, err := s.Endpoints.ListEndpoints(r.Context(), endpoints.ListFilter{OrgID: orgID})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	visible := make([]types.Endpoint, 0, len(items))
	for _, ep := range items {
		if _, ok, _ := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, ep.ID, "read"); ok {
			visible = append(visible, ep)
		}
	}
	updated := s.Endpoints.PingAll(r.Context(), visible)
	online, offline := 0, 0
	for _, ep := range updated {
		if ep.Status == "online" {
			online++
		} else {
			offline++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"total":   len(updated),
		"online":  online,
		"offline": offline,
		"items":   updated,
	})
}

func (s *Server) handleSyncPortainerEndpoints(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req struct {
		OrgID  string `json:"org_id"`
		ConnID string `json:"connection_id"`
	}
	_ = decodeJSON(r, &req)
	if req.OrgID == "" {
		req.OrgID = s.resolveDefaultOrgIDForClaims(r, claims)
	}
	if !s.Auth.RBAC.Enforce(claims, req.OrgID, "*", "*", "endpoint/*", "write") &&
		!s.Auth.RBAC.Enforce(claims, req.OrgID, "*", "*", "bridge/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	summary, err := s.Endpoints.SyncFromPortainer(r.Context(), req.OrgID, req.ConnID)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: req.OrgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "endpoint.sync_portainer", ResourceType: "portainer_sync", ResourceID: req.ConnID,
		DiffText: fmt.Sprintf("endpoints=%d groups=%d tags=%d", summary.EndpointsSynced, summary.GroupsSynced, summary.TagsSynced),
	})
	writeJSON(w, http.StatusOK, summary)
}

func (s *Server) handleWizardCommands(w http.ResponseWriter, r *http.Request, _ *auth.Claims) {
	q := r.URL.Query()
	cmds := s.Endpoints.BuildWizardCommands(
		q.Get("env_type"),
		q.Get("connect_mode"),
		q.Get("name"),
		q.Get("url"),
		q.Get("token"),
	)
	writeJSON(w, http.StatusOK, cmds)
}

// --- Endpoint Access Policies (Manage access) ---

func (s *Server) handleListEndpointAccess(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, r.PathValue("id"), "admin")
	if endpoints.ParseErrIsNotFound(err) {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	items, err := s.Endpoints.ListAccess(r.Context(), ep.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleSetEndpointAccess(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, r.PathValue("id"), "admin")
	if endpoints.ParseErrIsNotFound(err) {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	var req struct {
		Policies []endpoints.AccessEntryInput `json:"policies"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	updated, err := s.Endpoints.SetAccess(r.Context(), ep.ID, req.Policies)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: ep.OrgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "endpoint.access.update", ResourceType: "endpoint", ResourceID: ep.ID,
		DiffText: fmt.Sprintf("policies=%d", len(updated)),
	})
	writeJSON(w, http.StatusOK, updated)
}

// --- Groups & Tags ---

func (s *Server) handleListEndpointGroups(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := s.resolveDefaultOrgIDForClaims(r, claims)
	if !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "endpoint/*", "read") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	items, err := s.Endpoints.ListGroups(r.Context(), orgID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleCreateEndpointGroup(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req struct {
		OrgID       string   `json:"org_id"`
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Tags        []string `json:"tags"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	req.OrgID = strings.TrimSpace(req.OrgID)
	if req.OrgID == "" {
		req.OrgID = s.resolveDefaultOrgIDForClaims(r, claims)
	}
	if !s.Auth.RBAC.Enforce(claims, req.OrgID, "*", "*", "endpoint/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	grp, err := s.Endpoints.CreateGroup(r.Context(), req.OrgID, req.Name, req.Description, req.Tags)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, grp)
}

func (s *Server) handleUpdateEndpointGroup(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := s.resolveDefaultOrgIDForClaims(r, claims)
	var req struct {
		OrgID       string   `json:"org_id"`
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Tags        []string `json:"tags"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.OrgID != "" {
		orgID = req.OrgID
	}
	if !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "endpoint/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if err := s.Endpoints.UpdateGroup(r.Context(), orgID, r.PathValue("id"), req.Name, req.Description, req.Tags); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "updated"})
}

func (s *Server) handleDeleteEndpointGroup(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := s.resolveDefaultOrgIDForClaims(r, claims)
	if !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "endpoint/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if err := s.Endpoints.DeleteGroup(r.Context(), orgID, r.PathValue("id")); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleListEndpointTags(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := s.resolveDefaultOrgIDForClaims(r, claims)
	if !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "endpoint/*", "read") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	items, err := s.Endpoints.ListTags(r.Context(), orgID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleCreateEndpointTag(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req struct {
		OrgID string `json:"org_id"`
		Name  string `json:"name"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	req.OrgID = strings.TrimSpace(req.OrgID)
	if req.OrgID == "" {
		req.OrgID = s.resolveDefaultOrgIDForClaims(r, claims)
	}
	if !s.Auth.RBAC.Enforce(claims, req.OrgID, "*", "*", "endpoint/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	tag, err := s.Endpoints.CreateTag(r.Context(), req.OrgID, req.Name)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, tag)
}

func (s *Server) handleDeleteEndpointTag(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := s.resolveDefaultOrgIDForClaims(r, claims)
	if !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "endpoint/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if err := s.Endpoints.DeleteTag(r.Context(), orgID, r.PathValue("id")); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// --- Unified Live Docker & Kubernetes Proxy Handlers per Endpoint ---

func (s *Server) handleEndpointContainers(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, r.PathValue("id"), "read")
	if endpoints.ParseErrIsNotFound(err) {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	items, err := s.Endpoints.ListContainers(r.Context(), ep)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []types.ContainerSummary{}, "docker_error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleEndpointContainerAction(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, r.PathValue("id"), "operate")
	if endpoints.ParseErrIsNotFound(err) {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if err := s.Endpoints.ContainerAction(r.Context(), ep, r.PathValue("cid"), r.PathValue("action")); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleEndpointContainerLogs(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, r.PathValue("id"), "read")
	if endpoints.ParseErrIsNotFound(err) {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	tail := r.URL.Query().Get("tail")
	logs, err := s.Endpoints.ContainerLogs(r.Context(), ep, r.PathValue("cid"), tail)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"logs": logs})
}

func (s *Server) handleEndpointImages(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, r.PathValue("id"), "read")
	if endpoints.ParseErrIsNotFound(err) {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	items, err := s.Endpoints.ListImages(r.Context(), ep)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []types.ImageSummary{}, "docker_error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleEndpointPullImage(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, r.PathValue("id"), "operate")
	if endpoints.ParseErrIsNotFound(err) {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	var req struct {
		Image string `json:"image"`
	}
	if err := decodeJSON(r, &req); err != nil || req.Image == "" {
		writeError(w, http.StatusBadRequest, "image required")
		return
	}
	regAuth := s.resolveRegistryAuthForImage(r.Context(), ep.OrgID, req.Image)
	if err := s.Endpoints.PullImageWithAuth(r.Context(), ep, req.Image, regAuth); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "pulled"})
}

func (s *Server) handleEndpointRemoveImage(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, r.PathValue("id"), "operate")
	if endpoints.ParseErrIsNotFound(err) {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if err := s.Endpoints.RemoveImage(r.Context(), ep, r.PathValue("imageId")); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "removed"})
}

func (s *Server) handleEndpointVolumes(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, r.PathValue("id"), "read")
	if endpoints.ParseErrIsNotFound(err) {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	items, err := s.Endpoints.ListVolumes(r.Context(), ep)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []types.VolumeSummary{}, "docker_error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleEndpointCreateVolume(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, r.PathValue("id"), "operate")
	if endpoints.ParseErrIsNotFound(err) {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	var req struct {
		Name   string `json:"name"`
		Driver string `json:"driver"`
	}
	if err := decodeJSON(r, &req); err != nil || req.Name == "" {
		writeError(w, http.StatusBadRequest, "name required")
		return
	}
	v, err := s.Endpoints.CreateVolume(r.Context(), ep, req.Name, req.Driver)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, v)
}

func (s *Server) handleEndpointRemoveVolume(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, r.PathValue("id"), "operate")
	if endpoints.ParseErrIsNotFound(err) {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if err := s.Endpoints.RemoveVolume(r.Context(), ep, r.PathValue("name")); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "removed"})
}

func (s *Server) handleEndpointNetworks(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, r.PathValue("id"), "read")
	if endpoints.ParseErrIsNotFound(err) {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	items, err := s.Endpoints.ListNetworks(r.Context(), ep)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []types.NetworkSummary{}, "docker_error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleEndpointCreateNetwork(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, r.PathValue("id"), "operate")
	if endpoints.ParseErrIsNotFound(err) {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	var req struct {
		Name     string `json:"name"`
		Driver   string `json:"driver"`
		Internal bool   `json:"internal"`
	}
	if err := decodeJSON(r, &req); err != nil || req.Name == "" {
		writeError(w, http.StatusBadRequest, "name required")
		return
	}
	id, err := s.Endpoints.CreateNetwork(r.Context(), ep, req.Name, req.Driver, req.Internal)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "name": req.Name, "internal": req.Internal})
}

func (s *Server) handleEndpointRemoveNetwork(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, r.PathValue("id"), "operate")
	if endpoints.ParseErrIsNotFound(err) {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if err := s.Endpoints.RemoveNetwork(r.Context(), ep, r.PathValue("netId")); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "removed"})
}

func (s *Server) handleEndpointK8sNamespaces(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, r.PathValue("id"), "read")
	if endpoints.ParseErrIsNotFound(err) {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	items, err := s.Endpoints.ListK8sNamespaces(r.Context(), ep)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []types.K8sNamespaceSummary{}, "k8s_error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleEndpointK8sPods(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, r.PathValue("id"), "read")
	if endpoints.ParseErrIsNotFound(err) {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	items, err := s.Endpoints.ListK8sPods(r.Context(), ep, r.URL.Query().Get("namespace"))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []types.K8sPodSummary{}, "k8s_error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleEndpointK8sDeployments(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, r.PathValue("id"), "read")
	if endpoints.ParseErrIsNotFound(err) {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	items, err := s.Endpoints.ListK8sDeployments(r.Context(), ep, r.URL.Query().Get("namespace"))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []types.K8sDeploymentSummary{}, "k8s_error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleEndpointK8sPodLogs(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, r.PathValue("id"), "read")
	if endpoints.ParseErrIsNotFound(err) {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	logs, err := s.Endpoints.GetK8sPodLogs(r.Context(), ep, r.PathValue("namespace"), r.PathValue("name"), r.URL.Query().Get("tail"))
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"logs": logs})
}

func (s *Server) handleEndpointK8sDeletePod(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, r.PathValue("id"), "operate")
	if endpoints.ParseErrIsNotFound(err) {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	ns := r.PathValue("namespace")
	pod := r.PathValue("name")
	if err := s.Endpoints.DeleteK8sPod(r.Context(), ep, ns, pod); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: ep.OrgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "k8s.pod.delete", ResourceType: "k8s_pod", ResourceID: ns + "/" + pod,
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleEndpointK8sScaleDeployment(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, r.PathValue("id"), "operate")
	if endpoints.ParseErrIsNotFound(err) {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	var req struct {
		Replicas int `json:"replicas"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.Replicas < 0 || req.Replicas > 100 {
		writeError(w, http.StatusBadRequest, "replicas must be between 0 and 100")
		return
	}
	ns := r.PathValue("namespace")
	dep := r.PathValue("name")
	if err := s.Endpoints.ScaleK8sDeployment(r.Context(), ep, ns, dep, req.Replicas); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: ep.OrgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "k8s.deployment.scale", ResourceType: "k8s_deployment", ResourceID: ns + "/" + dep,
		DiffText: fmt.Sprintf("replicas=%d", req.Replicas),
	})
	writeJSON(w, http.StatusOK, map[string]any{"status": "scaled", "replicas": req.Replicas})
}

func (s *Server) handleEndpointK8sServices(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, r.PathValue("id"), "read")
	if endpoints.ParseErrIsNotFound(err) {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	items, err := s.Endpoints.ListK8sServices(r.Context(), ep, r.URL.Query().Get("namespace"))
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []types.K8sServiceSummary{}, "k8s_error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleEndpointK8sApply(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, r.PathValue("id"), "operate")
	if endpoints.ParseErrIsNotFound(err) {
		writeError(w, http.StatusNotFound, "endpoint not found")
		return
	}
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	var req struct {
		Namespace    string `json:"namespace"`
		ManifestYAML string `json:"manifest_yaml"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	results, err := s.Endpoints.ApplyK8sManifest(r.Context(), ep, req.Namespace, req.ManifestYAML)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: ep.OrgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "k8s.manifest.apply", ResourceType: "k8s_endpoint", ResourceID: ep.ID,
		DiffText: fmt.Sprintf("applied=%d", len(results)),
	})
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}
