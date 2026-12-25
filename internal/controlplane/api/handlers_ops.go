package api

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/kingpac-dev/compose-seaport/internal/agent/engine"
	"github.com/kingpac-dev/compose-seaport/internal/agent/hostops"
	"github.com/kingpac-dev/compose-seaport/internal/agent/proxy"
	"github.com/kingpac-dev/compose-seaport/internal/builder/scanner"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/audit"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/auth"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/bridge"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/endpoints"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/gitops"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/queue"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/swarm"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/templates"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

var validJoinTokenRegex = regexp.MustCompile(`^spt_[A-Za-z0-9_-]{16,128}$`)

// --- Docker Engine v29 Resources ---

func (s *Server) handleListContainers(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok := s.authorizeResourceEndpoint(w, r, claims, r.URL.Query().Get("endpoint_id"), "read")
	if !ok {
		return
	}
	if ep != nil {
		items, err := s.Endpoints.ListContainers(r.Context(), ep)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"items": []types.ContainerSummary{}, "docker_error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
		return
	}
	eng, err := s.activeEngine()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []types.ContainerSummary{}, "docker_error": err.Error()})
		return
	}
	items, err := eng.ListContainers(r.Context(), true)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []types.ContainerSummary{}, "docker_error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleContainerAction(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok := s.authorizeResourceEndpoint(w, r, claims, r.URL.Query().Get("endpoint_id"), "operate")
	if !ok {
		return
	}
	id := r.PathValue("id")
	action := r.PathValue("action")
	if ep != nil {
		if err := s.Endpoints.ContainerAction(r.Context(), ep, id, action); err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}
	eng, err := s.activeEngine()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	switch action {
	case "start":
		err = eng.StartContainer(r.Context(), id)
	case "stop":
		err = eng.StopContainer(r.Context(), id)
	case "restart":
		err = eng.RestartContainer(r.Context(), id)
	case "remove":
		err = eng.RemoveContainer(r.Context(), id, true)
	default:
		writeError(w, http.StatusBadRequest, "unsupported action")
		return
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleListImages(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok := s.authorizeResourceEndpoint(w, r, claims, r.URL.Query().Get("endpoint_id"), "read")
	if !ok {
		return
	}
	if ep != nil {
		items, err := s.Endpoints.ListImages(r.Context(), ep)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"items": []types.ImageSummary{}, "docker_error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
		return
	}
	eng, err := s.activeEngine()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []types.ImageSummary{}, "docker_error": err.Error()})
		return
	}
	items, err := eng.ListImages(r.Context())
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []types.ImageSummary{}, "docker_error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handlePullImage(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok := s.authorizeResourceEndpoint(w, r, claims, r.URL.Query().Get("endpoint_id"), "operate")
	if !ok {
		return
	}
	var req struct {
		Image string `json:"image"`
		OrgID string `json:"org_id"`
	}
	if err := decodeJSON(r, &req); err != nil || req.Image == "" {
		writeError(w, http.StatusBadRequest, "image required")
		return
	}
	orgID := strings.TrimSpace(req.OrgID)
	if orgID != "" && !claims.IsSuperAdmin && !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "endpoint/*", "write") && !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "stack/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if orgID == "" && ep != nil {
		orgID = ep.OrgID
	}
	if orgID == "" {
		orgID = s.resolveDefaultOrgIDForClaims(r, claims)
	}
	regAuth := s.resolveRegistryAuthForImage(r.Context(), orgID, req.Image)
	if ep != nil {
		if err := s.Endpoints.PullImageWithAuth(r.Context(), ep, req.Image, regAuth); err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "pulled"})
		return
	}
	eng, err := s.activeEngine()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if regAuth != "" {
		if ap, ok := eng.(interface {
			PullImageWithAuth(context.Context, string, string) error
		}); ok {
			err = ap.PullImageWithAuth(r.Context(), req.Image, regAuth)
		} else {
			err = eng.PullImage(r.Context(), req.Image)
		}
	} else {
		err = eng.PullImage(r.Context(), req.Image)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "pulled"})
}

func (s *Server) handleRemoveImage(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok := s.authorizeResourceEndpoint(w, r, claims, r.URL.Query().Get("endpoint_id"), "operate")
	if !ok {
		return
	}
	if ep != nil {
		if err := s.Endpoints.RemoveImage(r.Context(), ep, r.PathValue("id")); err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "removed"})
		return
	}
	eng, err := s.activeEngine()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if err := eng.RemoveImage(r.Context(), r.PathValue("id"), true); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "removed"})
}

func (s *Server) handleListVolumes(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok := s.authorizeResourceEndpoint(w, r, claims, r.URL.Query().Get("endpoint_id"), "read")
	if !ok {
		return
	}
	if ep != nil {
		items, err := s.Endpoints.ListVolumes(r.Context(), ep)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"items": []types.VolumeSummary{}, "docker_error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
		return
	}
	eng, err := s.activeEngine()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []types.VolumeSummary{}, "docker_error": err.Error()})
		return
	}
	items, err := eng.ListVolumes(r.Context())
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []types.VolumeSummary{}, "docker_error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleCreateVolume(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok := s.authorizeResourceEndpoint(w, r, claims, r.URL.Query().Get("endpoint_id"), "operate")
	if !ok {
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
	if ep != nil {
		v, err := s.Endpoints.CreateVolume(r.Context(), ep, req.Name, req.Driver)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, v)
		return
	}
	eng, err := s.activeEngine()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	v, err := eng.CreateVolume(r.Context(), req.Name, req.Driver)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, v)
}

func (s *Server) handleRemoveVolume(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok := s.authorizeResourceEndpoint(w, r, claims, r.URL.Query().Get("endpoint_id"), "operate")
	if !ok {
		return
	}
	if ep != nil {
		if err := s.Endpoints.RemoveVolume(r.Context(), ep, r.PathValue("name")); err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "removed"})
		return
	}
	eng, err := s.activeEngine()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if err := eng.RemoveVolume(r.Context(), r.PathValue("name"), false); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "removed"})
}

func (s *Server) handleBrowseArchive(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok := s.authorizeResourceEndpoint(w, r, claims, r.URL.Query().Get("endpoint_id"), "read")
	if !ok {
		return
	}
	target := r.URL.Query().Get("path")
	if target == "" {
		target = "/"
	}
	if ep != nil {
		entries, fileBytes, err := s.Endpoints.BrowseContainerArchive(r.Context(), ep, r.PathValue("id"), target)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"entries": entries,
			"content": string(fileBytes),
		})
		return
	}
	eng, err := s.activeEngine()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	entries, fileBytes, err := eng.BrowseContainerArchive(r.Context(), r.PathValue("id"), target)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"entries": entries,
		"content": string(fileBytes),
	})
}

func (s *Server) handleWriteContainerArchive(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok := s.authorizeResourceEndpoint(w, r, claims, r.URL.Query().Get("endpoint_id"), "operate")
	if !ok {
		return
	}
	var req struct {
		Dir      string `json:"dir"`
		Filename string `json:"filename"`
		Content  string `json:"content"`
	}
	if err := decodeJSON(r, &req); err != nil || req.Filename == "" {
		writeError(w, http.StatusBadRequest, "filename is required")
		return
	}
	if strings.ContainsAny(req.Filename, "/\\\x00") || req.Filename == "." || req.Filename == ".." {
		writeError(w, http.StatusBadRequest, "invalid filename")
		return
	}
	if req.Dir == "" {
		req.Dir = "/"
	}
	if ep != nil {
		if err := s.Endpoints.WriteContainerArchiveFile(r.Context(), ep, r.PathValue("id"), req.Dir, req.Filename, []byte(req.Content)); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "written"})
		return
	}
	eng, err := s.activeEngine()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if err := eng.WriteContainerArchiveFile(r.Context(), r.PathValue("id"), req.Dir, req.Filename, []byte(req.Content)); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "written"})
}

func (s *Server) handleDockerEvents(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok := s.authorizeResourceEndpoint(w, r, claims, r.URL.Query().Get("endpoint_id"), "read")
	if !ok {
		return
	}
	mins, _ := strconv.Atoi(r.URL.Query().Get("minutes"))
	if mins <= 0 {
		mins = 60
	}
	if ep != nil {
		items, err := s.Endpoints.ListRecentEvents(r.Context(), ep, mins)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"items": []map[string]any{}, "docker_error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
		return
	}
	eng, err := s.activeEngine()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []map[string]any{}, "docker_error": err.Error()})
		return
	}
	if ev, ok := eng.(interface {
		ListRecentEvents(context.Context, int) ([]map[string]any, error)
	}); ok {
		items, err := ev.ListRecentEvents(r.Context(), mins)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"items": []map[string]any{}, "docker_error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": []map[string]any{}})
}

func (s *Server) handleHostAudit(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok := s.authorizeResourceEndpoint(w, r, claims, r.URL.Query().Get("endpoint_id"), "read")
	if !ok {
		return
	}
	if ep != nil {
		res, err := s.Endpoints.AuditHostLogDrivers(r.Context(), ep)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"host": hostops.HostSummary(), "log_drivers": []hostops.LogDriverDiagnostic{}, "docker_error": err.Error()})
			return
		}
		if _, hasHost := res["host"]; !hasHost {
			res["host"] = hostops.HostSummary()
		}
		writeJSON(w, http.StatusOK, res)
		return
	}
	eng, err := s.activeEngine()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"host": hostops.HostSummary(), "log_drivers": []hostops.LogDriverDiagnostic{}, "docker_error": err.Error()})
		return
	}
	diags, err := engine.AuditLogDrivers(r.Context(), eng)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"host": hostops.HostSummary(), "log_drivers": []hostops.LogDriverDiagnostic{}, "docker_error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"host":        hostops.HostSummary(),
		"log_drivers": diags,
	})
}

func (s *Server) handleListNetworks(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok := s.authorizeResourceEndpoint(w, r, claims, r.URL.Query().Get("endpoint_id"), "read")
	if !ok {
		return
	}
	if ep != nil {
		items, err := s.Endpoints.ListNetworks(r.Context(), ep)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"items": []types.NetworkSummary{}, "docker_error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items})
		return
	}
	eng, err := s.activeEngine()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []types.NetworkSummary{}, "docker_error": err.Error()})
		return
	}
	items, err := eng.ListNetworks(r.Context())
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []types.NetworkSummary{}, "docker_error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) handleCreateNetwork(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok := s.authorizeResourceEndpoint(w, r, claims, r.URL.Query().Get("endpoint_id"), "operate")
	if !ok {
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
	if ep != nil {
		id, err := s.Endpoints.CreateNetwork(r.Context(), ep, req.Name, req.Driver, req.Internal)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"id": id, "name": req.Name, "internal": req.Internal})
		return
	}
	eng, err := s.activeEngine()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	id, err := eng.CreateNetwork(r.Context(), req.Name, req.Driver, req.Internal)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "name": req.Name, "internal": req.Internal})
}

func (s *Server) handleRemoveNetwork(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok := s.authorizeResourceEndpoint(w, r, claims, r.URL.Query().Get("endpoint_id"), "operate")
	if !ok {
		return
	}
	if ep != nil {
		if err := s.Endpoints.RemoveNetwork(r.Context(), ep, r.PathValue("id")); err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "removed"})
		return
	}
	eng, err := s.activeEngine()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	if err := eng.RemoveNetwork(r.Context(), r.PathValue("id")); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "removed"})
}

func (s *Server) handleInspectContainer(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok := s.authorizeResourceEndpoint(w, r, claims, r.URL.Query().Get("endpoint_id"), "read")
	if !ok {
		return
	}
	cid := r.PathValue("id")
	if ep != nil {
		out, err := s.Endpoints.InspectContainer(r.Context(), ep, cid)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	eng, err := s.activeEngine()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	out, err := eng.InspectContainer(r.Context(), cid)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleContainerStats(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok := s.authorizeResourceEndpoint(w, r, claims, r.URL.Query().Get("endpoint_id"), "read")
	if !ok {
		return
	}
	cid := r.PathValue("id")
	if ep != nil {
		out, err := s.Endpoints.ContainerStats(r.Context(), ep, cid)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, out)
		return
	}
	eng, err := s.activeEngine()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	raw, err := eng.ContainerStatsOnce(r.Context(), cid)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, endpoints.SummarizeContainerStats(raw))
}

func (s *Server) handlePruneResources(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok := s.authorizeResourceEndpoint(w, r, claims, r.URL.Query().Get("endpoint_id"), "operate")
	if !ok {
		return
	}
	var req struct {
		Kind string `json:"kind"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	switch req.Kind {
	case "containers", "images", "volumes", "networks":
	default:
		writeError(w, http.StatusBadRequest, "kind must be containers, images, volumes, or networks")
		return
	}
	if ep != nil {
		rep, err := s.Endpoints.PruneResources(r.Context(), ep, req.Kind)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, rep)
		return
	}
	eng, err := s.activeEngine()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	pe, ok := eng.(interface {
		PruneResources(context.Context, string) (map[string]any, error)
	})
	if !ok {
		writeError(w, http.StatusNotImplemented, "prune not supported on current engine")
		return
	}
	rep, err := pe.PruneResources(r.Context(), req.Kind)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

// --- Secrets Vault, Queue, GitOps, Proxy ---

func (s *Server) handleListSecrets(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := r.URL.Query().Get("org_id")
	scopeType := r.URL.Query().Get("scope_type")
	scopeID := r.URL.Query().Get("scope_id")
	if !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "secret/*", "read") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	items, err := s.Vault.ListSecrets(r.Context(), orgID, scopeType, scopeID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleSetSecret(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req struct {
		OrgID     string `json:"org_id"`
		ScopeType string `json:"scope_type"`
		ScopeID   string `json:"scope_id"`
		KeyName   string `json:"key_name"`
		Value     string `json:"value"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if !s.Auth.RBAC.Enforce(claims, req.OrgID, "*", "*", "secret/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if err := s.verifyScopeBelongsToOrg(r.Context(), req.OrgID, req.ScopeType, req.ScopeID); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	item, err := s.Vault.SetSecret(r.Context(), req.OrgID, req.ScopeType, req.ScopeID, req.KeyName, req.Value)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: req.OrgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "secret.set", ResourceType: "secret", ResourceID: item.ID,
	})
	writeJSON(w, http.StatusCreated, item)
}

func (s *Server) handleDeleteSecret(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := r.URL.Query().Get("org_id")
	if !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "secret/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if err := s.Vault.DeleteSecret(r.Context(), orgID, r.PathValue("id")); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
	if orgID != "" && !claims.IsSuperAdmin && !s.Auth.RBAC.HasAnyOrgRole(r.Context(), claims, orgID) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	jobs, err := s.Queue.ListJobs(r.Context(), r.URL.Query().Get("node_id"), 50)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if claims.IsSuperAdmin && orgID == "" {
		if jobs == nil {
			jobs = []queue.Job{}
		}
		writeJSON(w, http.StatusOK, jobs)
		return
	}
	visible := make([]queue.Job, 0, len(jobs))
	for _, j := range jobs {
		var p struct {
			StackID string `json:"stack_id"`
		}
		_ = json.Unmarshal(j.Payload, &p)
		if p.StackID != "" {
			if ok, stOrg, _ := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, p.StackID, "read"); ok {
				if orgID == "" || stOrg == orgID {
					visible = append(visible, j)
				}
			}
			continue
		}
		if j.ServerPartition != "" {
			if n, nerr := s.Store.GetNode(r.Context(), j.ServerPartition); nerr == nil {
				if orgID != "" && n.OrgID != orgID {
					continue
				}
				if claims.IsSuperAdmin || s.Auth.RBAC.Enforce(claims, n.OrgID, "*", "*", "node/*", "read") {
					visible = append(visible, j)
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, visible)
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	jobID := r.PathValue("id")
	j, err := s.Queue.GetJob(r.Context(), jobID)
	if err != nil {
		writeError(w, http.StatusNotFound, "job not found")
		return
	}
	if !claims.IsSuperAdmin {
		allowed := false
		var p struct {
			StackID string `json:"stack_id"`
		}
		_ = json.Unmarshal(j.Payload, &p)
		if p.StackID != "" {
			allowed, _, _ = s.Auth.RBAC.AuthorizeStack(r.Context(), claims, p.StackID, "deploy")
		} else if j.ServerPartition != "" {
			if n, nerr := s.Store.GetNode(r.Context(), j.ServerPartition); nerr == nil {
				allowed = s.Auth.RBAC.Enforce(claims, n.OrgID, "*", "*", "node/*", "write")
			}
		}
		if !allowed {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
	}
	if err := s.Queue.Cancel(r.Context(), jobID); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "cancelled"})
}

func (s *Server) handleListGitSources(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
	if orgID != "" && !claims.IsSuperAdmin && !s.Auth.RBAC.HasAnyOrgRole(r.Context(), claims, orgID) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	sources, err := s.GitOps.ListGitSources(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	visible := make([]gitops.GitSource, 0, len(sources))
	for _, gs := range sources {
		if ok, stOrg, _ := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, gs.StackID, "read"); ok {
			if orgID != "" && stOrg != orgID {
				continue
			}
			gs.WebhookSecret = ""
			visible = append(visible, gs)
		}
	}
	writeJSON(w, http.StatusOK, visible)
}

func (s *Server) handleSaveGitSource(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var gs gitops.GitSource
	if err := decodeJSON(r, &gs); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	ok, _, err := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, gs.StackID, "write")
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if s.previewLink(r.Context(), gs.StackID) != nil {
		writeError(w, http.StatusBadRequest, "a pull request preview follows the Git source of the stack it belongs to")
		return
	}
	previewEnv := gs.PreviewEnv
	gs.PreviewEnv = ""
	if gs.WebhookSecret, err = s.sealWebhookSecret(gs.WebhookSecret); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.GitOps.UpsertGitSource(r.Context(), &gs); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.GitOps.SyncBuildConfigFromSource(r.Context(), &gs, s.Vault); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Preview variables are write-only: a blank value keeps what is stored, and switching previews off removes it.
	switch {
	case !gs.PRPreviewEnabled:
		err = s.GitOps.DeletePreviewEnv(r.Context(), gs.StackID)
	case strings.TrimSpace(previewEnv) != "":
		s.Vault.Redactor().Add(previewEnv)
		err = s.GitOps.SavePreviewEnv(r.Context(), gs.StackID, previewEnv, s.Vault)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if stored, lerr := s.GitOps.LoadPreviewEnv(r.Context(), gs.StackID, s.Vault); lerr == nil {
		gs.HasPreviewEnv = stored != ""
	}
	gs.WebhookSecret = ""
	writeJSON(w, http.StatusCreated, gs)
}

func (s *Server) sealWebhookSecret(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	s.Vault.Redactor().Add(plain)
	sealed, err := s.Vault.SealString(plain)
	if err != nil {
		return "", fmt.Errorf("seal webhook secret: %w", err)
	}
	return sealed, nil
}

// openWebhookSecret also accepts plaintext secrets stored before v2.2.
func (s *Server) openWebhookSecret(stored string) string {
	if plain, err := s.Vault.OpenString(stored); err == nil {
		return plain
	}
	if strings.HasPrefix(stored, "gcm:") {
		return ""
	}
	return stored
}

// saveGitSourceForNewStack registers the webhook source and .env baseline of a stack created from a repository.
func (s *Server) saveGitSourceForNewStack(ctx context.Context, stackID, repoURL, branch string, watchPaths []string, webhookSecret, repoEnv string) error {
	sealed, err := s.sealWebhookSecret(webhookSecret)
	if err != nil {
		return err
	}
	if err := s.GitOps.UpsertGitSource(ctx, &gitops.GitSource{
		StackID:       stackID,
		Provider:      gitops.DetectProvider(repoURL),
		RepoURL:       repoURL,
		Branch:        branch,
		WatchPaths:    watchPaths,
		WebhookSecret: sealed,
	}); err != nil {
		return err
	}
	return s.GitOps.SaveRepoEnvBaseline(ctx, stackID, repoEnv, s.Vault)
}

func (s *Server) handleSyncGitSource(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	id := r.PathValue("id")
	var stackID, branch string
	if err := s.Store.QueryRow(r.Context(), `SELECT stack_id, branch FROM git_sources WHERE id = ?`, id).Scan(&stackID, &branch); err != nil {
		writeError(w, http.StatusNotFound, "git source not found")
		return
	}
	ok, _, err := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, stackID, "deploy")
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	st, err := s.Store.GetStack(r.Context(), stackID)
	if err != nil {
		writeError(w, http.StatusNotFound, "stack not found")
		return
	}
	job, err := s.Queue.Enqueue(r.Context(), queue.EnqueueRequest{
		ServerPartition: st.NodeID,
		ServiceFIFOKey:  st.NodeID + ":" + st.ID,
		JobType:         "gitops_deploy",
		Payload: map[string]any{
			"stack_id":   st.ID,
			"commit_sha": "manual-sync:" + branch,
		},
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) handleDeleteGitSource(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	id := r.PathValue("id")
	var stackID string
	if err := s.Store.QueryRow(r.Context(), `SELECT stack_id FROM git_sources WHERE id = ?`, id).Scan(&stackID); err != nil {
		writeError(w, http.StatusNotFound, "git source not found")
		return
	}
	ok, _, err := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, stackID, "write")
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if _, err := s.Store.Exec(r.Context(), `DELETE FROM git_sources WHERE id = ?`, id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if _, err := s.Store.Exec(r.Context(), `UPDATE git_stack_configs SET gitops_updates = 0, updated_at = ? WHERE stack_id = ?`, db.NowMillis(), stackID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Without a Git source no webhook can announce that a pull request was closed, so its previews go now.
	_ = s.GitOps.DeletePreviewEnv(r.Context(), stackID)
	if st, gerr := s.Store.GetStack(r.Context(), stackID); gerr == nil {
		if previews, perr := s.GitOps.ListPreviews(r.Context(), stackID); perr == nil {
			for _, p := range previews {
				_, _ = s.enqueuePreviewCleanup(r.Context(), st, p.PRNumber, "git-source-deleted")
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleGitWebhook(w http.ResponseWriter, r *http.Request) {
	stackID := r.PathValue("stackId")
	gs, err := s.GitOps.GetGitSourceByStack(r.Context(), stackID)
	if err != nil {
		writeError(w, http.StatusNotFound, "git source not found")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "read body failed")
		return
	}
	gs.WebhookSecret = s.openWebhookSecret(gs.WebhookSecret)
	if gs.WebhookSecret == "" {
		writeError(w, http.StatusUnauthorized, "webhook secret is not configured on this git source")
		return
	}
	isGitLab := false
	if sig := r.Header.Get("X-Hub-Signature-256"); sig != "" {
		if !gitops.VerifyGitHubSignature(gs.WebhookSecret, body, sig) {
			writeError(w, http.StatusUnauthorized, "invalid webhook signature")
			return
		}
	} else if tok := r.Header.Get("X-Gitlab-Token"); tok != "" {
		isGitLab = true
		if !gitops.VerifyGitLabToken(gs.WebhookSecret, tok) {
			writeError(w, http.StatusUnauthorized, "invalid gitlab token")
			return
		}
	} else {
		writeError(w, http.StatusUnauthorized, "missing webhook signature")
		return
	}

	var ev *gitops.WebhookEvent
	if isGitLab {
		ev, err = gitops.ParseGitLabPayload(body)
	} else {
		evType := r.Header.Get("X-GitHub-Event")
		if evType == "" {
			evType = "push"
		}
		if evType != "push" && evType != "pull_request" {
			writeJSON(w, http.StatusOK, map[string]string{"status": "skipped", "reason": "event ignored"})
			return
		}
		ev, err = gitops.ParseGitHubPayload(evType, body)
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	st, err := s.Store.GetStack(r.Context(), stackID)
	if err != nil {
		writeError(w, http.StatusNotFound, "stack not found")
		return
	}
	action, skipReason := gitops.EvaluateTrigger(gs, ev)
	if ev.PREvent == "closed" && ev.PRNumber > 0 {
		// A closed pull request loses its preview even after previews or webhook updates were switched off.
		if existing, _ := s.GitOps.GetPreviewByPR(r.Context(), stackID, ev.PRNumber); existing != nil {
			action = "cleanup_preview"
		}
		if action != "cleanup_preview" {
			writeJSON(w, http.StatusOK, map[string]string{"status": "skipped", "reason": skipReason})
			return
		}
		job, err := s.enqueuePreviewCleanup(r.Context(), st, ev.PRNumber, ev.CommitSHA)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusAccepted, job)
		return
	}
	if action == "" {
		writeJSON(w, http.StatusOK, map[string]string{"status": "skipped", "reason": skipReason})
		return
	}
	if cfg, _, cerr := s.GitOps.GetStackBuildConfig(r.Context(), stackID); cerr == nil && cfg.RepoURL != "" && !cfg.GitOpsUpdates {
		writeJSON(w, http.StatusOK, map[string]string{"status": "skipped", "reason": "gitops updates are disabled for this stack"})
		return
	}
	req := queue.EnqueueRequest{
		ServerPartition: st.NodeID,
		ServiceFIFOKey:  st.NodeID + ":" + st.ID,
		JobType:         "gitops_" + action,
		Payload:         map[string]any{"stack_id": st.ID, "commit_sha": ev.CommitSHA, "pr_number": ev.PRNumber},
	}
	if action == "deploy_preview" {
		// A preview has its own queue lane, so it never delays the stack itself. A failed preview is not retried
		// blindly: the usual causes (policy, name clash, broken compose file) need a new push to change.
		req.ServiceFIFOKey = previewFIFOKey(st.NodeID, st.ID, ev.PRNumber)
		req.Payload = previewJobPayload{StackID: st.ID, CommitSHA: ev.CommitSHA, PRNumber: ev.PRNumber, Branch: ev.Branch}
		req.MaxAttempts = 1
	}
	job, err := s.Queue.Enqueue(r.Context(), req)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) handleListProxyRoutes(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
	if orgID != "" && !claims.IsSuperAdmin && !s.Auth.RBAC.HasAnyOrgRole(r.Context(), claims, orgID) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	rows, err := s.Store.Query(r.Context(), `
		SELECT r.id, r.stack_id, r.driver, r.domains_json, r.upstream_addrs_json, r.enable_tls, r.challenge_type, r.dns_provider,
		       COALESCE(p.geo_region, 'global'), COALESCE(p.lb_policy, 'first'), COALESCE(p.health_path, ''),
		       COALESCE(p.health_interval_sec, 15), COALESCE(p.failover_addrs_json, '[]')
		FROM proxy_routes r
		LEFT JOIN proxy_route_policies p ON p.route_id = r.id
		ORDER BY r.updated_at DESC`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	type rawRoute struct {
		id, sid, drv, domJ, upJ, chType, dnsP string
		tlsInt                                int
		geoRegion, lbPolicy, healthPath       string
		healthIntervalSec                     int
		failoverJ                             string
	}
	var scanned []rawRoute
	for rows.Next() {
		var rr rawRoute
		if err := rows.Scan(
			&rr.id, &rr.sid, &rr.drv, &rr.domJ, &rr.upJ, &rr.tlsInt, &rr.chType, &rr.dnsP,
			&rr.geoRegion, &rr.lbPolicy, &rr.healthPath, &rr.healthIntervalSec, &rr.failoverJ,
		); err == nil {
			scanned = append(scanned, rr)
		}
	}
	_ = rows.Close()
	for _, rr := range scanned {
		ok, stOrg, _ := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, rr.sid, "read")
		if !ok || (orgID != "" && stOrg != orgID) {
			continue
		}
		doms, ups, failovers := []string{}, []string{}, []string{}
		_ = json.Unmarshal([]byte(rr.domJ), &doms)
		_ = json.Unmarshal([]byte(rr.upJ), &ups)
		_ = json.Unmarshal([]byte(rr.failoverJ), &failovers)
		out = append(out, map[string]any{
			"id": rr.id, "stack_id": rr.sid, "driver": rr.drv, "domains": doms, "upstream_addrs": ups,
			"enable_tls": rr.tlsInt == 1, "challenge_type": rr.chType, "dns_provider": rr.dnsP,
			"geo_region": rr.geoRegion, "lb_policy": rr.lbPolicy, "health_path": rr.healthPath,
			"health_interval_sec": rr.healthIntervalSec, "failover_addrs": failovers,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleApplyProxyRoute(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req struct {
		StackID           string   `json:"stack_id"`
		RouteID           string   `json:"route_id"`
		Domains           []string `json:"domains"`
		UpstreamAddrs     []string `json:"upstream_addrs"`
		EnableTLS         bool     `json:"enable_tls"`
		ChallengeType     string   `json:"challenge_type"`
		DNSProvider       string   `json:"dns_provider"`
		GeoRegion         string   `json:"geo_region"`
		LBPolicy          string   `json:"lb_policy"`
		HealthCheckPath   string   `json:"health_path"`
		HealthIntervalSec int      `json:"health_interval_sec"`
		FailoverAddrs     []string `json:"failover_addrs"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	ok, orgID, err := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, req.StackID, "write")
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	st, err := s.Store.GetStack(r.Context(), req.StackID)
	if err != nil {
		writeError(w, http.StatusNotFound, "stack not found")
		return
	}
	if req.RouteID == "" {
		req.RouteID = st.Name
	}
	if strings.TrimSpace(req.GeoRegion) == "" {
		req.GeoRegion = "global"
	}
	if strings.TrimSpace(req.LBPolicy) == "" {
		req.LBPolicy = "first"
	}
	if req.HealthIntervalSec <= 0 {
		req.HealthIntervalSec = 15
	}
	spec := proxy.RouteSpec{
		RouteID:           req.RouteID,
		Domains:           req.Domains,
		UpstreamAddrs:     req.UpstreamAddrs,
		EnableTLS:         req.EnableTLS,
		ChallengeType:     req.ChallengeType,
		DNSProvider:       req.DNSProvider,
		GeoRegion:         req.GeoRegion,
		LBPolicy:          req.LBPolicy,
		HealthCheckPath:   req.HealthCheckPath,
		HealthIntervalSec: req.HealthIntervalSec,
		FailoverAddrs:     req.FailoverAddrs,
	}
	if err := s.callAgent(r.Context(), st.NodeID, "proxy.apply_route", spec, nil); err != nil {
		// Still report error cleanly unless proxy driver isn't reachable in dev; allow explicit validation errors through
		if strings.Contains(err.Error(), "invalid") || strings.Contains(err.Error(), "unsupported") || strings.Contains(err.Error(), "requires") {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	domJ, _ := json.Marshal(req.Domains)
	upJ, _ := json.Marshal(req.UpstreamAddrs)
	failJ, _ := json.Marshal(req.FailoverAddrs)
	tlsInt := 0
	if req.EnableTLS {
		tlsInt = 1
	}
	now := db.NowMillis()
	routeID := db.NewID()
	var existingID string
	if err := s.Store.QueryRow(r.Context(), `SELECT id FROM proxy_routes WHERE stack_id = ? LIMIT 1`, req.StackID).Scan(&existingID); err == nil {
		routeID = existingID
		_, err = s.Store.Exec(r.Context(),
			`UPDATE proxy_routes SET driver = ?, domains_json = ?, upstream_addrs_json = ?, enable_tls = ?, challenge_type = ?, dns_provider = ?, updated_at = ? WHERE id = ?`,
			st.ProxyDriver, string(domJ), string(upJ), tlsInt, req.ChallengeType, req.DNSProvider, now, routeID,
		)
	} else {
		_, err = s.Store.Exec(r.Context(),
			`INSERT INTO proxy_routes (id, stack_id, driver, domains_json, upstream_addrs_json, enable_tls, challenge_type, dns_provider, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			routeID, req.StackID, st.ProxyDriver, string(domJ), string(upJ), tlsInt, req.ChallengeType, req.DNSProvider, now, now,
		)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_, _ = s.Store.Exec(r.Context(),
		`INSERT INTO proxy_route_policies (route_id, geo_region, lb_policy, health_path, health_interval_sec, failover_addrs_json, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(route_id) DO UPDATE SET
		   geo_region = excluded.geo_region,
		   lb_policy = excluded.lb_policy,
		   health_path = excluded.health_path,
		   health_interval_sec = excluded.health_interval_sec,
		   failover_addrs_json = excluded.failover_addrs_json,
		   updated_at = excluded.updated_at`,
		routeID, req.GeoRegion, req.LBPolicy, req.HealthCheckPath, req.HealthIntervalSec, string(failJ), now,
	)
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: orgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "proxy.route.apply", ResourceType: "proxy_route", ResourceID: routeID,
	})
	writeJSON(w, http.StatusCreated, map[string]any{
		"id": routeID, "route_id": req.RouteID, "stack_id": req.StackID, "driver": st.ProxyDriver,
		"domains": req.Domains, "upstream_addrs": req.UpstreamAddrs, "enable_tls": req.EnableTLS,
		"challenge_type": req.ChallengeType, "dns_provider": req.DNSProvider,
	})
}

func (s *Server) handleDeleteProxyRoute(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	routeID := r.PathValue("id")
	var stackID string
	if err := s.Store.QueryRow(r.Context(), `SELECT stack_id FROM proxy_routes WHERE id = ?`, routeID).Scan(&stackID); err != nil {
		writeError(w, http.StatusNotFound, "proxy route not found")
		return
	}
	ok, _, err := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, stackID, "write")
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if st, serr := s.Store.GetStack(r.Context(), stackID); serr == nil {
		_ = s.callAgent(r.Context(), st.NodeID, "proxy.delete_route", map[string]string{"route_id": st.Name}, nil)
	}
	if _, err := s.Store.Exec(r.Context(), `DELETE FROM proxy_routes WHERE id = ?`, routeID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// --- Nodes, Enrollment, Telemetry, Backups ---

func (s *Server) handleListNodes(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := r.URL.Query().Get("org_id")
	nodes, err := s.Store.ListNodes(r.Context(), orgID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var out []types.Node
	for _, n := range nodes {
		if s.Auth.RBAC.Enforce(claims, n.OrgID, "*", "*", "node/*", "read") {
			if s.Hub != nil && n.ID != "local-node" {
				if s.Hub.IsConnected(n.ID) && n.Status != "maintenance" {
					n.Status = "online"
				}
			}
			out = append(out, n)
		}
	}
	if out == nil {
		out = []types.Node{}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateJoinToken(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req struct {
		OrgID    string `json:"org_id"`
		NodeName string `json:"node_name"`
		Role     string `json:"role"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if err := security.ValidateName("node", req.NodeName); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Role != "" && req.Role != "runtime" && req.Role != "build" && req.Role != "hybrid" {
		writeError(w, http.StatusBadRequest, "invalid node role (must be runtime, build, or hybrid)")
		return
	}
	if !s.Auth.RBAC.Enforce(claims, req.OrgID, "*", "*", "node/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	tok, err := s.Hub.CreateJoinToken(r.Context(), req.OrgID, req.NodeName, req.Role, s.Cfg.PublicURL)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, tok)
}

func (s *Server) handleAgentEnroll(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
	}
	if err := decodeJSON(r, &req); err != nil || req.Token == "" {
		writeError(w, http.StatusBadRequest, "token required")
		return
	}
	creds, err := s.Hub.EnrollAgent(r.Context(), req.Token, s.resolveReachableTunnelAddr())
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, creds)
}

func (s *Server) handleInstallScript(w http.ResponseWriter, r *http.Request) {
	tok := r.URL.Query().Get("token")
	if !validJoinTokenRegex.MatchString(tok) {
		writeError(w, http.StatusBadRequest, "invalid join token format")
		return
	}
	sum := sha256.Sum256([]byte(tok))
	hashHex := hex.EncodeToString(sum[:])
	var exp int64
	var usedAt *int64
	if err := s.Store.QueryRow(r.Context(), `SELECT expires_at, used_at FROM join_tokens WHERE token_hash = ?`, hashHex).Scan(&exp, &usedAt); err != nil {
		writeError(w, http.StatusNotFound, "join token not found")
		return
	}
	if usedAt != nil || db.NowMillis() > exp {
		writeError(w, http.StatusGone, "join token already used or expired")
		return
	}
	w.Header().Set("Content-Type", "text/x-shellscript")
	script := fmt.Sprintf(`#!/usr/bin/env sh
set -eu
echo "=== Compose Seaport Outbound Host Agent Installer ==="
mkdir -p /opt/stacks /var/lib/seaport-agent
cat <<'EOF' >/var/lib/seaport-agent/agent.env
SEAPORT_CONTROL_URL=%s
SEAPORT_TUNNEL_ADDR=%s
SEAPORT_JOIN_TOKEN=%s
SEAPORT_STACKS_DIR=/opt/stacks
EOF
chmod 600 /var/lib/seaport-agent/agent.env
echo "Agent environment saved to /var/lib/seaport-agent/agent.env"
echo "Run seaport-agent container or systemd unit to establish outbound mTLS + yamux tunnel."
`, s.Cfg.PublicURL, s.resolveReachableTunnelAddr(), tok)
	_, _ = w.Write([]byte(script))
}

func (s *Server) handleNodeTelemetry(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	nodeID := r.PathValue("id")
	n, nodeErr := s.Store.GetNode(r.Context(), nodeID)
	if !claims.IsSuperAdmin {
		if nodeErr != nil || !s.Auth.RBAC.Enforce(claims, n.OrgID, "*", "*", "node/*", "read") {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
	}
	var sample types.TelemetrySample
	if err := s.callAgent(r.Context(), nodeID, "telemetry.sample", struct{}{}, &sample); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	orgID := ""
	if n != nil {
		orgID = n.OrgID
	}
	if sample.NodeID == "" {
		sample.NodeID = nodeID
	}
	s.recordTelemetrySample(r.Context(), orgID, sample)
	writeJSON(w, http.StatusOK, sample)
}

func (s *Server) handleListBackups(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
	if orgID != "" && !claims.IsSuperAdmin && !s.Auth.RBAC.HasAnyOrgRole(r.Context(), claims, orgID) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	rows, err := s.Store.Query(r.Context(), `SELECT id, stack_id, schedule_cron, s3_endpoint, s3_bucket, retention_days, db_type, db_service, created_at FROM backup_configs ORDER BY created_at DESC`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	type rawCfg struct {
		id, sid, cron, ep, bkt, dbType, dbSvc string
		ret                                   int
		ca                                    int64
	}
	var scanned []rawCfg
	for rows.Next() {
		var rc rawCfg
		if err := rows.Scan(&rc.id, &rc.sid, &rc.cron, &rc.ep, &rc.bkt, &rc.ret, &rc.dbType, &rc.dbSvc, &rc.ca); err == nil {
			scanned = append(scanned, rc)
		}
	}
	_ = rows.Close()
	out := []map[string]any{}
	for _, rc := range scanned {
		ok, stOrg, _ := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, rc.sid, "read")
		if !ok || (orgID != "" && stOrg != orgID) {
			continue
		}
		hasS3, hasPassword := s.backupCredentialFlags(r.Context(), rc.id)
		out = append(out, map[string]any{
			"id": rc.id, "stack_id": rc.sid, "schedule_cron": rc.cron, "s3_endpoint": rc.ep,
			"s3_bucket": rc.bkt, "retention_days": rc.ret, "db_type": rc.dbType, "db_service": rc.dbSvc, "created_at": rc.ca,
			"has_s3_credentials": hasS3, "has_restic_password": hasPassword,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleListBackupRuns(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
	if orgID != "" && !claims.IsSuperAdmin && !s.Auth.RBAC.HasAnyOrgRole(r.Context(), claims, orgID) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	rows, err := s.Store.Query(r.Context(),
		`SELECT r.id, r.config_id, c.stack_id, r.kind, r.status, r.snapshot_id, r.size_bytes, r.duration_ms, r.message, r.created_at
		 FROM backup_runs r JOIN backup_configs c ON r.config_id = c.id ORDER BY r.created_at DESC LIMIT 50`,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	type rawRun struct {
		id, cfgID, stackID, kind, status, snap, msg string
		sz, dur, ca                                 int64
	}
	var scanned []rawRun
	for rows.Next() {
		var rr rawRun
		if rows.Scan(&rr.id, &rr.cfgID, &rr.stackID, &rr.kind, &rr.status, &rr.snap, &rr.sz, &rr.dur, &rr.msg, &rr.ca) == nil {
			scanned = append(scanned, rr)
		}
	}
	_ = rows.Close()
	out := []map[string]any{}
	for _, rr := range scanned {
		ok, stOrg, _ := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, rr.stackID, "read")
		if !ok || (orgID != "" && stOrg != orgID) {
			continue
		}
		out = append(out, map[string]any{
			"id": rr.id, "config_id": rr.cfgID, "stack_id": rr.stackID, "kind": rr.kind,
			"status": rr.status, "snapshot_id": rr.snap, "size_bytes": rr.sz, "duration_ms": rr.dur,
			"message": rr.msg, "created_at": rr.ca,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateBackupConfig(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req struct {
		StackID       string `json:"stack_id"`
		ScheduleCron  string `json:"schedule_cron"`
		S3Endpoint    string `json:"s3_endpoint"`
		S3Bucket      string `json:"s3_bucket"`
		RetentionDays int    `json:"retention_days"`
		DBType        string `json:"db_type"`
		DBService     string `json:"db_service"`
		backupCredentials
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	ok, _, err := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, req.StackID, "write")
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	req.S3Bucket, req.S3Endpoint = strings.TrimSpace(req.S3Bucket), strings.TrimSpace(req.S3Endpoint)
	if req.S3Bucket != "" {
		if _, rerr := hostops.ResticRepository(req.S3Endpoint, req.S3Bucket); rerr != nil {
			writeError(w, http.StatusBadRequest, rerr.Error())
			return
		}
	}
	if strings.TrimSpace(req.DBService) != "" {
		svc := strings.TrimSpace(req.DBService)
		if strings.HasPrefix(svc, "-") || strings.ContainsAny(svc, " \t\r\n/\\\x00") {
			writeError(w, http.StatusBadRequest, "invalid db_service name")
			return
		}
		req.DBService = svc
	}
	if req.ScheduleCron == "" {
		req.ScheduleCron = "0 2 * * *"
	}
	if req.RetentionDays <= 0 {
		req.RetentionDays = 14
	}
	id := db.NewID()
	_, err = s.Store.Exec(r.Context(),
		`INSERT INTO backup_configs (id, stack_id, schedule_cron, s3_endpoint, s3_bucket, retention_days, db_type, db_service, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, req.StackID, req.ScheduleCron, req.S3Endpoint, req.S3Bucket, req.RetentionDays, req.DBType, req.DBService, db.NowMillis(),
	)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.saveBackupCredentials(r.Context(), id, req.backupCredentials); err != nil {
		_, _ = s.Store.Exec(r.Context(), `DELETE FROM backup_configs WHERE id = ?`, id)
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	hasS3, hasPassword := s.backupCredentialFlags(r.Context(), id)
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "stack_id": req.StackID, "has_s3_credentials": hasS3, "has_restic_password": hasPassword})
}

func (s *Server) handleDeleteBackupConfig(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	id := r.PathValue("id")
	var stackID string
	if err := s.Store.QueryRow(r.Context(), `SELECT stack_id FROM backup_configs WHERE id = ?`, id).Scan(&stackID); err != nil {
		writeError(w, http.StatusNotFound, "backup config not found")
		return
	}
	ok, orgID, err := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, stackID, "write")
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	_, _ = s.Store.Exec(r.Context(), `DELETE FROM backup_runs WHERE config_id = ?`, id)
	if _, err := s.Store.Exec(r.Context(), `DELETE FROM backup_configs WHERE id = ?`, id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: orgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "backup.delete", ResourceType: "backup_config", ResourceID: id,
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleRunBackup(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	configID := r.PathValue("id")
	var stackID string
	if err := s.Store.QueryRow(r.Context(), `SELECT stack_id FROM backup_configs WHERE id = ?`, configID).Scan(&stackID); err != nil {
		writeError(w, http.StatusNotFound, "backup config not found")
		return
	}
	ok, orgID, err := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, stackID, "write")
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	st, err := s.Store.GetStack(r.Context(), stackID)
	if err != nil {
		writeError(w, http.StatusNotFound, "stack not found")
		return
	}
	runID, err := s.enqueueBackupRun(r.Context(), configID, st, "dual_path")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: orgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "backup.run", ResourceType: "backup", ResourceID: configID,
	})
	writeJSON(w, http.StatusAccepted, map[string]any{"run_id": runID})
}

// --- Portainer.io Bridge & Migration ---

func (s *Server) handlePortainerList(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := r.URL.Query().Get("org_id")
	if !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "bridge/*", "read") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	conns, err := s.Bridge.ListConnections(r.Context(), orgID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if conns == nil {
		conns = []types.PortainerConnection{}
	}
	writeJSON(w, http.StatusOK, conns)
}

func (s *Server) handlePortainerConnect(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req struct {
		OrgID            string `json:"org_id"`
		Name             string `json:"name"`
		BaseURL          string `json:"base_url"`
		APIKey           string `json:"api_key"`
		AllowInsecureTLS bool   `json:"allow_insecure_tls"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if !s.Auth.RBAC.Enforce(claims, req.OrgID, "*", "*", "bridge/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	conn, err := s.Bridge.Connect(r.Context(), req.OrgID, req.Name, req.BaseURL, req.APIKey, req.AllowInsecureTLS)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, conn)
}

func (s *Server) handlePortainerEndpoints(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := r.URL.Query().Get("org_id")
	if !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "bridge/*", "read") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	eps, err := s.Bridge.ListEndpoints(r.Context(), orgID, r.PathValue("connId"))
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, eps)
}

func (s *Server) handlePortainerStacks(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := r.URL.Query().Get("org_id")
	if !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "bridge/*", "read") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	stacks, err := s.Bridge.ListStacks(r.Context(), orgID, r.PathValue("connId"))
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, stacks)
}

func (s *Server) handlePortainerContainers(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := r.URL.Query().Get("org_id")
	if !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "bridge/*", "read") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	epID, err := bridge.ParseEndpointID(r.PathValue("epId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid endpoint id")
		return
	}
	raw, err := s.Bridge.ProxyDockerContainers(r.Context(), orgID, r.PathValue("connId"), epID)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, raw)
}

func (s *Server) handlePortainerContainerAction(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := r.URL.Query().Get("org_id")
	if !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "bridge/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	epID, err := bridge.ParseEndpointID(r.PathValue("epId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid endpoint id")
		return
	}
	if err := s.Bridge.ProxyDockerAction(r.Context(), orgID, r.PathValue("connId"), epID, r.PathValue("ctrId"), r.PathValue("action")); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handlePortainerAudit(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := r.URL.Query().Get("org_id")
	if !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "bridge/*", "read") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	sid, err := strconv.Atoi(r.PathValue("stackId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid stackId")
		return
	}
	rep, err := s.Bridge.AnalyzeMigrationReadiness(r.Context(), orgID, r.PathValue("connId"), sid)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) handlePortainerTakeover(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req struct {
		OrgID string `json:"org_id"`
		bridge.TakeoverRequest
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if !s.Auth.RBAC.Enforce(claims, req.OrgID, "*", "*", "bridge/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if err := s.verifyScopeBelongsToOrg(r.Context(), req.OrgID, "env", req.TargetEnvID); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	if err := s.verifyNodeBelongsToOrg(r.Context(), req.OrgID, req.TargetNodeID, claims.IsSuperAdmin); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	if err := s.Org.CheckStackQuota(r.Context(), req.OrgID); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	if status, err := s.checkStackOverwrite(r.Context(), claims, req.TargetNodeID, req.StackSlug, req.TargetEnvID, false); err != nil {
		writeError(w, status, err.Error())
		return
	}
	if yamlContent, yErr := s.Bridge.GetStackFile(r.Context(), req.OrgID, req.ConnectionID, req.PortainerStackID); yErr == nil {
		if verr := security.ValidateComposeSecurity(yamlContent, claims.IsSuperAdmin); verr != nil {
			writeError(w, http.StatusForbidden, verr.Error())
			return
		}
	}
	st, err := s.Bridge.ExecuteFileFirstTakeover(r.Context(), req.OrgID, req.TakeoverRequest, s)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: req.OrgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "portainer.takeover", ResourceType: "stack", ResourceID: st.ID,
	})
	writeJSON(w, http.StatusCreated, st)
}

// --- Templates, Scanner, Audit, Notifications, OIDC, Swarm, Upgrade ---

func (s *Server) handleListTemplates(w http.ResponseWriter, _ *http.Request, _ *auth.Claims) {
	writeJSON(w, http.StatusOK, templates.BuiltinCatalog())
}

func (s *Server) handleParsePortainerCatalog(w http.ResponseWriter, r *http.Request, _ *auth.Claims) {
	var req struct {
		JSON string `json:"json"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	items, err := templates.ParsePortainerV3Catalog([]byte(req.JSON))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleDeployTemplate(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req struct {
		TemplateID     string              `json:"template_id"`
		EnvID          string              `json:"env_id"`
		NodeID         string              `json:"node_id"`
		ProjectSlug    string              `json:"project_slug"`
		StackName      string              `json:"stack_name"`
		Values         map[string]string   `json:"values"`
		Template       *types.TemplateItem `json:"template,omitempty"`
		DotEnvOverride string              `json:"dot_env_override,omitempty"`
		DeployNow      bool                `json:"deploy_now,omitempty"`
		AccessMode     string              `json:"access_mode,omitempty"`
		CreateOnly     bool                `json:"create_only,omitempty"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if err := security.ValidateName("project", req.ProjectSlug); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := security.ValidateName("stack", req.StackName); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	orgID, projID, err := s.Store.GetEnvironmentScope(r.Context(), req.EnvID)
	if err != nil {
		writeError(w, http.StatusNotFound, "environment not found")
		return
	}
	if !s.Auth.RBAC.Enforce(claims, orgID, projID, req.EnvID, "stack/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	if err := s.Org.CheckStackQuota(r.Context(), orgID); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	if req.NodeID == "" {
		req.NodeID = "local-node"
	}
	if err := s.verifyNodeBelongsToOrg(r.Context(), orgID, req.NodeID, claims.IsSuperAdmin); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	accessMode, status, err := s.parseStackAccessMode(req.AccessMode, claims, orgID, projID, req.EnvID)
	if err != nil {
		writeError(w, status, err.Error())
		return
	}
	if req.DeployNow {
		if n, nerr := s.Store.GetNode(r.Context(), req.NodeID); nerr == nil && n != nil && n.Status == "maintenance" {
			writeError(w, http.StatusConflict, "target node is in maintenance mode; resume node before deploying")
			return
		}
	}
	if status, err := s.checkStackOverwrite(r.Context(), claims, req.NodeID, req.StackName, req.EnvID, req.CreateOnly); err != nil {
		writeError(w, status, err.Error())
		return
	}
	tpl := req.Template
	if tpl == nil {
		for _, item := range templates.BuiltinCatalog() {
			if item.ID == req.TemplateID {
				c := item
				tpl = &c
				break
			}
		}
	}
	if tpl == nil && req.TemplateID != "" {
		var it types.TemplateItem
		var varsJSON string
		if qerr := s.Store.QueryRow(r.Context(),
			`SELECT id, name, description, category, compose_yaml, variables_json FROM custom_templates WHERE id = ? AND org_id = ?`,
			req.TemplateID, orgID,
		).Scan(&it.ID, &it.Name, &it.Description, &it.Category, &it.ComposeYAML, &varsJSON); qerr == nil {
			it.Format = "custom"
			_ = json.Unmarshal([]byte(varsJSON), &it.Variables)
			tpl = &it
		}
	}
	if tpl == nil {
		writeError(w, http.StatusNotFound, "template not found")
		return
	}
	composeYAML, dotEnv := templates.RenderTemplate(*tpl, req.Values)
	dotEnv = gitops.MergeDotEnv(dotEnv, req.DotEnvOverride)
	if err := security.ValidateComposeSecurity(composeYAML, claims.IsSuperAdmin); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	files := types.StackFiles{
		ComposeFilename: "compose.yaml",
		ComposeYAML:     composeYAML,
		DotEnv:          dotEnv,
	}
	diskPath, err := s.WriteStackFiles(r.Context(), req.NodeID, req.ProjectSlug, req.StackName, files)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	newID := db.NewID()
	st := &types.Stack{
		ID:          newID,
		EnvID:       req.EnvID,
		NodeID:      req.NodeID,
		Name:        req.StackName,
		ProjectSlug: req.ProjectSlug,
		DiskPath:    diskPath,
		Status:      "saved",
	}
	if err := s.Store.UpsertStack(r.Context(), st); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.recordStackRevision(r.Context(), st.ID, claims.Email, "Deployed from template "+tpl.Name, files)
	var buildCfg *gitops.StackBuildConfig
	if s.GitOps != nil {
		cfg := &gitops.StackBuildConfig{
			StackID:     st.ID,
			BuildMethod: "custom_template",
			AccessMode:  accessMode,
		}
		if cfgErr := s.GitOps.UpsertStackBuildConfig(r.Context(), cfg, "", s.Vault); cfgErr != nil {
			if st.ID == newID {
				_ = s.Store.DeleteStackRecord(r.Context(), st.ID)
			}
			writeError(w, http.StatusInternalServerError, fmt.Sprintf("save stack build config: %v", cfgErr))
			return
		}
		buildCfg = cfg
	}
	var jobID, deployErr string
	if req.DeployNow {
		jobID, deployErr = s.enqueueInitialDeploy(r.Context(), st)
	}
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: orgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "template.deploy", ResourceType: "stack", ResourceID: st.ID,
	})
	writeJSON(w, http.StatusCreated, struct {
		*types.Stack
		BuildMethod string                   `json:"build_method,omitempty"`
		JobID       string                   `json:"job_id,omitempty"`
		DeployError string                   `json:"deploy_error,omitempty"`
		BuildConfig *gitops.StackBuildConfig `json:"build_config,omitempty"`
	}{
		Stack:       st,
		BuildMethod: "custom_template",
		JobID:       jobID,
		DeployError: deployErr,
		BuildConfig: buildCfg,
	})
}

func (s *Server) handleLintCompose(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req struct {
		ComposeYAML string `json:"compose_yaml"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	findings, err := scanner.LintComposeSecurity(req.ComposeYAML, claims.IsSuperAdmin)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if findings == nil {
		findings = []scanner.LintFinding{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"findings": findings})
}

func (s *Server) handleScanImage(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := s.resolveDefaultOrgIDForClaims(r, claims)
	if !claims.IsSuperAdmin && !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "stack/*", "read") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	var req struct {
		Image string `json:"image"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	rep, err := scanner.ScanImage(r.Context(), req.Image)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func csvSafeCell(v string) string {
	if v == "" {
		return ""
	}
	switch v[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + v
	}
	return v
}

// hideAdminOnlyStackLogs removes audit entries (which embed compose diffs) of stacks the caller may not read.
func (s *Server) hideAdminOnlyStackLogs(ctx context.Context, claims *auth.Claims, logs []types.AuditLog) []types.AuditLog {
	visible := make([]types.AuditLog, 0, len(logs))
	hidden := map[string]bool{}
	for _, l := range logs {
		if !claims.IsSuperAdmin && l.ResourceType == "stack" {
			hide, seen := hidden[l.ResourceID]
			if !seen {
				adminOnly, err := s.Store.IsStackAdminOnly(ctx, l.ResourceID)
				hide = err != nil
				if adminOnly {
					ok, _, aerr := s.Auth.RBAC.AuthorizeStack(ctx, claims, l.ResourceID, "read")
					hide = aerr != nil || !ok
				}
				hidden[l.ResourceID] = hide
			}
			if hide {
				continue
			}
		}
		visible = append(visible, l)
	}
	return visible
}

func (s *Server) handleListAuditLogs(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := r.URL.Query().Get("org_id")
	if !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "audit/*", "read") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	q := r.URL.Query()
	format := strings.ToLower(strings.TrimSpace(q.Get("format")))
	limit := 100
	if format == "csv" {
		limit = 500
	}
	logs, err := s.Audit.ListLogsFiltered(r.Context(), orgID, q.Get("action"), q.Get("resource_type"), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	logs = s.hideAdminOnlyStackLogs(r.Context(), claims, logs)
	if format == "csv" {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="seaport-audit.csv"`)
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"id", "created_at_utc", "actor_email", "actor_ip", "action", "resource_type", "resource_id", "diff_text"})
		for _, a := range logs {
			ts := ""
			if a.CreatedAt > 0 {
				ts = time.UnixMilli(a.CreatedAt).UTC().Format(time.RFC3339)
			}
			_ = cw.Write([]string{
				csvSafeCell(a.ID),
				csvSafeCell(ts),
				csvSafeCell(a.ActorEmail),
				csvSafeCell(a.ActorIP),
				csvSafeCell(a.Action),
				csvSafeCell(a.ResourceType),
				csvSafeCell(a.ResourceID),
				csvSafeCell(a.DiffText),
			})
		}
		cw.Flush()
		return
	}
	writeJSON(w, http.StatusOK, logs)
}

func (s *Server) handleListNotifications(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := r.URL.Query().Get("org_id")
	if !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "project/*", "read") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	ch, err := s.Audit.ListChannels(r.Context(), orgID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if ch == nil {
		ch = []audit.NotificationChannel{}
	}
	writeJSON(w, http.StatusOK, ch)
}

func (s *Server) handleAddNotification(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var ch audit.NotificationChannel
	if err := decodeJSON(r, &ch); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if !s.Auth.RBAC.Enforce(claims, ch.OrgID, "*", "*", "project/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	ch.Enabled = true
	if err := s.Audit.AddChannel(r.Context(), &ch); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, ch)
}

func (s *Server) handleDeleteNotification(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := r.URL.Query().Get("org_id")
	if !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "project/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	_ = s.Audit.DeleteChannel(r.Context(), orgID, r.PathValue("id"))
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleGetOIDC(w http.ResponseWriter, _ *http.Request, claims *auth.Claims) {
	if !claims.IsSuperAdmin {
		writeError(w, http.StatusForbidden, "superadmin required")
		return
	}
	writeJSON(w, http.StatusOK, s.Auth.OIDC.Status())
}

func (s *Server) handleConfigureOIDC(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	if !claims.IsSuperAdmin {
		writeError(w, http.StatusForbidden, "superadmin required")
		return
	}
	var cfg auth.OIDCConfig
	if err := decodeJSON(r, &cfg); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if strings.TrimSpace(cfg.ClientSecret) == "" {
		if raw, serr := s.Store.GetSetting(r.Context(), "oidc_config"); serr == nil && raw != "" {
			var prev auth.OIDCConfig
			if json.Unmarshal([]byte(raw), &prev) == nil && prev.ClientSecret != "" {
				secret := prev.ClientSecret
				if strings.HasPrefix(secret, "gcm:") && s.Vault != nil {
					if plain, verr := s.Vault.OpenString(secret); verr == nil {
						secret = plain
					}
				}
				cfg.ClientSecret = secret
			}
		}
	}
	if err := s.Auth.OIDC.Configure(r.Context(), cfg); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.SavePersistedOIDC(r.Context(), cfg); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.Auth.OIDC.Status())
}

func (s *Server) handleSwarmStatus(w http.ResponseWriter, r *http.Request, _ *auth.Claims) {
	swarmActive := false
	if s.LocalAgent != nil && s.LocalAgent.Engine != nil {
		if sa, ok := s.LocalAgent.Engine.(interface{ SwarmActive(context.Context) bool }); ok {
			swarmActive = sa.SwarmActive(r.Context())
		}
	}
	writeJSON(w, http.StatusOK, swarm.InspectDockerDaemonConfig("/etc/docker/daemon.json", swarmActive))
}

func (s *Server) handleUpgradePlan(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	if !claims.IsSuperAdmin {
		writeError(w, http.StatusForbidden, "superadmin required")
		return
	}
	var req struct {
		TargetTag string `json:"target_tag"`
	}
	_ = decodeJSON(r, &req)
	if req.TargetTag == "" {
		req.TargetTag = "latest"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ready",
		"command": fmt.Sprintf("seaport-upgrader -tag %s -compose /opt/seaport/compose.yaml", req.TargetTag),
		"note":    "Zero-interrupt upgrade swaps only the Control Plane service under exclusive flock without stopping user stacks.",
	})
}
