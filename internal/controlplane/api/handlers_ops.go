package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/kingpac-dev/compose-seaport/internal/agent/hostops"
	"github.com/kingpac-dev/compose-seaport/internal/agent/proxy"
	"github.com/kingpac-dev/compose-seaport/internal/builder/scanner"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/audit"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/auth"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/bridge"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/gitops"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/queue"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/swarm"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/templates"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

// --- Docker Engine v29 Resources ---

func (s *Server) handleListContainers(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	if epID := r.URL.Query().Get("endpoint_id"); epID != "" {
		ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, epID, "read")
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
	id := r.PathValue("id")
	action := r.PathValue("action")
	if epID := r.URL.Query().Get("endpoint_id"); epID != "" {
		ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, epID, "operate")
		if err != nil || !ok {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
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
	if epID := r.URL.Query().Get("endpoint_id"); epID != "" {
		ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, epID, "read")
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
	var req struct {
		Image string `json:"image"`
	}
	if err := decodeJSON(r, &req); err != nil || req.Image == "" {
		writeError(w, http.StatusBadRequest, "image required")
		return
	}
	if epID := r.URL.Query().Get("endpoint_id"); epID != "" {
		ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, epID, "operate")
		if err != nil || !ok {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
		if err := s.Endpoints.PullImage(r.Context(), ep, req.Image); err != nil {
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
	if err := eng.PullImage(r.Context(), req.Image); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "pulled"})
}

func (s *Server) handleRemoveImage(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	if epID := r.URL.Query().Get("endpoint_id"); epID != "" {
		ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, epID, "operate")
		if err != nil || !ok {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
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
	if epID := r.URL.Query().Get("endpoint_id"); epID != "" {
		ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, epID, "read")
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
	var req struct {
		Name   string `json:"name"`
		Driver string `json:"driver"`
	}
	if err := decodeJSON(r, &req); err != nil || req.Name == "" {
		writeError(w, http.StatusBadRequest, "name required")
		return
	}
	if epID := r.URL.Query().Get("endpoint_id"); epID != "" {
		ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, epID, "operate")
		if err != nil || !ok {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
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
	if epID := r.URL.Query().Get("endpoint_id"); epID != "" {
		ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, epID, "operate")
		if err != nil || !ok {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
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

func (s *Server) handleBrowseArchive(w http.ResponseWriter, r *http.Request, _ *auth.Claims) {
	eng, err := s.activeEngine()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	target := r.URL.Query().Get("path")
	if target == "" {
		target = "/"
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

func (s *Server) handleListNetworks(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	if epID := r.URL.Query().Get("endpoint_id"); epID != "" {
		ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, epID, "read")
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
	var req struct {
		Name     string `json:"name"`
		Driver   string `json:"driver"`
		Internal bool   `json:"internal"`
	}
	if err := decodeJSON(r, &req); err != nil || req.Name == "" {
		writeError(w, http.StatusBadRequest, "name required")
		return
	}
	if epID := r.URL.Query().Get("endpoint_id"); epID != "" {
		ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, epID, "operate")
		if err != nil || !ok {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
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
	if epID := r.URL.Query().Get("endpoint_id"); epID != "" {
		ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, epID, "operate")
		if err != nil || !ok {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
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

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request, _ *auth.Claims) {
	jobs, err := s.Queue.ListJobs(r.Context(), r.URL.Query().Get("node_id"), 50)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, jobs)
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request, _ *auth.Claims) {
	if err := s.Queue.Cancel(r.Context(), r.PathValue("id")); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "cancelled"})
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
	if err := s.GitOps.UpsertGitSource(r.Context(), &gs); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, gs)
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
	if gs.WebhookSecret != "" {
		if sig := r.Header.Get("X-Hub-Signature-256"); sig != "" {
			if !gitops.VerifyGitHubSignature(gs.WebhookSecret, body, sig) {
				writeError(w, http.StatusUnauthorized, "invalid webhook signature")
				return
			}
		} else if tok := r.Header.Get("X-Gitlab-Token"); tok != "" {
			if !gitops.VerifyGitLabToken(gs.WebhookSecret, tok) {
				writeError(w, http.StatusUnauthorized, "invalid gitlab token")
				return
			}
		} else {
			writeError(w, http.StatusUnauthorized, "missing webhook signature")
			return
		}
	}
	evType := r.Header.Get("X-GitHub-Event")
	if evType == "" {
		evType = "push"
	}
	ev, err := gitops.ParseGitHubPayload(evType, body)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	trigger, action := gitops.ShouldTrigger(gs, ev)
	if !trigger {
		writeJSON(w, http.StatusOK, map[string]string{"status": "skipped", "reason": "branch or watch_paths did not match"})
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
		JobType:         "gitops_" + action,
		Payload:         map[string]any{"stack_id": st.ID, "commit_sha": ev.CommitSHA, "pr_number": ev.PRNumber},
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) handleListProxyRoutes(w http.ResponseWriter, r *http.Request, _ *auth.Claims) {
	rows, err := s.Store.Query(r.Context(), `SELECT id, stack_id, driver, domains_json, upstream_addrs_json, enable_tls, challenge_type, dns_provider FROM proxy_routes ORDER BY updated_at DESC`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var id, sid, drv, domJ, upJ, chType, dnsP string
		var tlsInt int
		if err := rows.Scan(&id, &sid, &drv, &domJ, &upJ, &tlsInt, &chType, &dnsP); err != nil {
			continue
		}
		var doms, ups []string
		_ = json.Unmarshal([]byte(domJ), &doms)
		_ = json.Unmarshal([]byte(upJ), &ups)
		out = append(out, map[string]any{
			"id": id, "stack_id": sid, "driver": drv, "domains": doms, "upstream_addrs": ups,
			"enable_tls": tlsInt == 1, "challenge_type": chType, "dns_provider": dnsP,
		})
	}
	if out == nil {
		out = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleApplyProxyRoute(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req struct {
		StackID       string   `json:"stack_id"`
		RouteID       string   `json:"route_id"`
		Domains       []string `json:"domains"`
		UpstreamAddrs []string `json:"upstream_addrs"`
		EnableTLS     bool     `json:"enable_tls"`
		ChallengeType string   `json:"challenge_type"`
		DNSProvider   string   `json:"dns_provider"`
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
	st, err := s.Store.GetStack(r.Context(), req.StackID)
	if err != nil {
		writeError(w, http.StatusNotFound, "stack not found")
		return
	}
	if req.RouteID == "" {
		req.RouteID = st.Name
	}
	spec := proxy.RouteSpec{
		RouteID:       req.RouteID,
		Domains:       req.Domains,
		UpstreamAddrs: req.UpstreamAddrs,
		EnableTLS:     req.EnableTLS,
		ChallengeType: req.ChallengeType,
		DNSProvider:   req.DNSProvider,
	}
	_ = s.callAgent(r.Context(), st.NodeID, "proxy.apply_route", spec, nil)
	domJ, _ := json.Marshal(req.Domains)
	upJ, _ := json.Marshal(req.UpstreamAddrs)
	tlsInt := 0
	if req.EnableTLS {
		tlsInt = 1
	}
	now := db.NowMillis()
	_, _ = s.Store.Exec(r.Context(),
		`INSERT INTO proxy_routes (id, stack_id, driver, domains_json, upstream_addrs_json, enable_tls, challenge_type, dns_provider, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		db.NewID(), req.StackID, st.ProxyDriver, string(domJ), string(upJ), tlsInt, req.ChallengeType, req.DNSProvider, now, now,
	)
	writeJSON(w, http.StatusCreated, spec)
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
				if s.Hub.IsConnected(n.ID) {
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
	creds, err := s.Hub.EnrollAgent(r.Context(), req.Token, s.Cfg.TunnelAddr)
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, creds)
}

func (s *Server) handleInstallScript(w http.ResponseWriter, r *http.Request) {
	tok := r.URL.Query().Get("token")
	w.Header().Set("Content-Type", "text/x-shellscript")
	script := fmt.Sprintf(`#!/usr/bin/env sh
set -eu
echo "=== Compose Seaport Outbound Host Agent Installer ==="
mkdir -p /opt/stacks /var/lib/seaport-agent
cat <<'EOF' >/var/lib/seaport-agent/agent.env
SEAPORT_CONTROL_URL=%s
SEAPORT_JOIN_TOKEN=%s
SEAPORT_STACKS_DIR=/opt/stacks
EOF
chmod 600 /var/lib/seaport-agent/agent.env
echo "Agent environment saved to /var/lib/seaport-agent/agent.env"
echo "Run seaport-agent container or systemd unit to establish outbound mTLS + yamux tunnel."
`, s.Cfg.PublicURL, tok)
	_, _ = w.Write([]byte(script))
}

func (s *Server) handleNodeTelemetry(w http.ResponseWriter, r *http.Request, _ *auth.Claims) {
	nodeID := r.PathValue("id")
	var sample types.TelemetrySample
	if err := s.callAgent(r.Context(), nodeID, "telemetry.sample", struct{}{}, &sample); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, sample)
}

func (s *Server) handleListBackups(w http.ResponseWriter, r *http.Request, _ *auth.Claims) {
	rows, err := s.Store.Query(r.Context(), `SELECT id, stack_id, schedule_cron, s3_endpoint, s3_bucket, retention_days, db_type, db_service, created_at FROM backup_configs ORDER BY created_at DESC`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var id, sid, cron, ep, bkt, dbType, dbSvc string
		var ret int
		var ca int64
		if err := rows.Scan(&id, &sid, &cron, &ep, &bkt, &ret, &dbType, &dbSvc, &ca); err != nil {
			continue
		}
		out = append(out, map[string]any{
			"id": id, "stack_id": sid, "schedule_cron": cron, "s3_endpoint": ep,
			"s3_bucket": bkt, "retention_days": ret, "db_type": dbType, "db_service": dbSvc, "created_at": ca,
		})
	}
	if out == nil {
		out = []map[string]any{}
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
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "stack_id": req.StackID})
}

func (s *Server) handleRunBackup(w http.ResponseWriter, r *http.Request, _ *auth.Claims) {
	configID := r.PathValue("id")
	var stackID, dbType, dbSvc, s3Bucket string
	err := s.Store.QueryRow(r.Context(), `SELECT stack_id, db_type, db_service, s3_bucket FROM backup_configs WHERE id = ?`, configID).
		Scan(&stackID, &dbType, &dbSvc, &s3Bucket)
	if err != nil {
		writeError(w, http.StatusNotFound, "backup config not found")
		return
	}
	var dumpCmd string
	if dbType != "" && dbType != "none" && dbSvc != "" {
		if bin, args, cerr := hostops.BuildLogicalDumpCommand(hostops.LogicalDumpSpec{
			DBType: dbType, ContainerName: dbSvc, OutputPath: "/tmp/dump",
		}); cerr == nil {
			dumpCmd = bin + " " + strings.Join(args, " ")
		}
	}
	resticCmd := "restic " + strings.Join(hostops.BuildResticBackupArgs("s3:"+s3Bucket, "/opt/stacks"), " ")
	runID := db.NewID()
	_, _ = s.Store.Exec(r.Context(),
		`INSERT INTO backup_runs (id, config_id, kind, status, snapshot_id, message, created_at) VALUES (?, ?, 'dual_path', 'queued', ?, ?, ?)`,
		runID, configID, "snap-"+runID[:8], fmt.Sprintf("Logical: %s | Restic: %s", dumpCmd, resticCmd), db.NowMillis(),
	)
	writeJSON(w, http.StatusAccepted, map[string]any{"run_id": runID, "logical_cmd": dumpCmd, "restic_cmd": resticCmd})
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
		TemplateID  string            `json:"template_id"`
		EnvID       string            `json:"env_id"`
		NodeID      string            `json:"node_id"`
		ProjectSlug string            `json:"project_slug"`
		StackName   string            `json:"stack_name"`
		Values      map[string]string `json:"values"`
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
	var tpl *types.TemplateItem
	for _, item := range templates.BuiltinCatalog() {
		if item.ID == req.TemplateID {
			c := item
			tpl = &c
			break
		}
	}
	if tpl == nil {
		writeError(w, http.StatusNotFound, "template not found")
		return
	}
	composeYAML, dotEnv := templates.RenderTemplate(*tpl, req.Values)
	if req.NodeID == "" {
		req.NodeID = "local-node"
	}
	diskPath, err := s.WriteStackFiles(r.Context(), req.NodeID, req.ProjectSlug, req.StackName, types.StackFiles{
		ComposeFilename: "compose.yaml",
		ComposeYAML:     composeYAML,
		DotEnv:          dotEnv,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	st := &types.Stack{
		ID:          db.NewID(),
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
	writeJSON(w, http.StatusCreated, st)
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

func (s *Server) handleScanImage(w http.ResponseWriter, r *http.Request, _ *auth.Claims) {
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

func (s *Server) handleListAuditLogs(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := r.URL.Query().Get("org_id")
	if !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "audit/*", "read") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	logs, err := s.Audit.ListLogs(r.Context(), orgID, 100)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if logs == nil {
		logs = []types.AuditLog{}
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
	if err := s.Auth.OIDC.Configure(r.Context(), cfg); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.Auth.OIDC.Status())
}

func (s *Server) handleSwarmStatus(w http.ResponseWriter, _ *http.Request, _ *auth.Claims) {
	writeJSON(w, http.StatusOK, swarm.InspectDockerDaemonConfig("/etc/docker/daemon.json", false))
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
