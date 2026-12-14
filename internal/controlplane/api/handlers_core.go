package api

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/kingpac-dev/compose-seaport/internal/agent/composeclient"
	"github.com/kingpac-dev/compose-seaport/internal/agent/securefs"
	"github.com/kingpac-dev/compose-seaport/internal/agent/streammux"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/audit"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/auth"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/queue"
	"github.com/kingpac-dev/compose-seaport/pkg/rpc"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	dockerStatus := "unavailable"
	if s.LocalAgent != nil && s.LocalAgent.Engine != nil {
		if ver, err := s.LocalAgent.Engine.Ping(r.Context()); err == nil {
			dockerStatus = "ok (api v" + ver + ")"
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"service": "compose-seaport",
		"docker":  dockerStatus,
	})
}

func (s *Server) handleSetupStatus(w http.ResponseWriter, r *http.Request) {
	st, err := s.Auth.SetupStatus(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleSetupComplete(w http.ResponseWriter, r *http.Request) {
	var req auth.SetupRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json payload")
		return
	}
	u, err := s.Auth.CompleteSetupWizard(r.Context(), req)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	tok, err := s.Auth.IssueSessionForUser(u)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	auth.SetSessionCookie(w, tok, r.TLS != nil, auth.DefaultSessionTTL)
	writeJSON(w, http.StatusCreated, map[string]any{"user": u, "token": tok})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	u, tok, err := s.Auth.Login(r.Context(), req.Email, req.Password)
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	auth.SetSessionCookie(w, tok, r.TLS != nil, auth.DefaultSessionTTL)
	writeJSON(w, http.StatusOK, map[string]any{"user": u, "token": tok})
}

func (s *Server) handleLogout(w http.ResponseWriter, _ *http.Request) {
	auth.ClearSessionCookie(w)
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged_out"})
}

func (s *Server) handleMe(w http.ResponseWriter, _ *http.Request, claims *auth.Claims) {
	writeJSON(w, http.StatusOK, claims)
}

func (s *Server) handleOIDCLogin(w http.ResponseWriter, _ *http.Request) {
	u, _, err := s.Auth.OIDC.AuthCodeURL()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"redirect_url": u})
}

func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	code := r.URL.Query().Get("code")
	if code == "" {
		writeError(w, http.StatusBadRequest, "missing code")
		return
	}
	sub, email, name, err := s.Auth.OIDC.Exchange(r.Context(), code)
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	u, err := s.Store.GetUserByEmail(r.Context(), strings.ToLower(email))
	if err != nil {
		u = &db.User{
			Email:        strings.ToLower(email),
			DisplayName:  name,
			PasswordHash: "oidc-only",
			OIDCSubject:  sub,
		}
		if cerr := s.Store.CreateUser(r.Context(), u); cerr != nil {
			writeError(w, http.StatusInternalServerError, cerr.Error())
			return
		}
	}
	tok, err := s.Auth.IssueSessionForUser(u)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	auth.SetSessionCookie(w, tok, r.TLS != nil, auth.DefaultSessionTTL)
	http.Redirect(w, r, "/", http.StatusFound)
}

func (s *Server) handleListOrgs(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgs, err := s.Org.ListOrganizations(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var allowed []types.Organization
	for _, o := range orgs {
		if s.Auth.RBAC.Enforce(claims, o.ID, "*", "*", "project/*", "read") || s.Auth.RBAC.Enforce(claims, o.ID, "*", "*", "stack/*", "read") {
			allowed = append(allowed, o)
		}
	}
	if allowed == nil {
		allowed = []types.Organization{}
	}
	writeJSON(w, http.StatusOK, allowed)
}

func (s *Server) handleCreateOrg(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	if !claims.IsSuperAdmin {
		writeError(w, http.StatusForbidden, "superadmin required")
		return
	}
	var req struct {
		Name string `json:"name"`
		Slug string `json:"slug"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	o, err := s.Org.CreateOrganization(r.Context(), req.Name, req.Slug)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, o)
}

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := r.URL.Query().Get("org_id")
	if orgID != "" && !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "project/*", "read") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	projs, err := s.Org.ListProjects(r.Context(), orgID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var filtered []types.Project
	for _, p := range projs {
		if s.Auth.RBAC.Enforce(claims, p.OrgID, p.ID, "*", "stack/*", "read") || s.Auth.RBAC.Enforce(claims, p.OrgID, p.ID, "*", "project/*", "read") {
			filtered = append(filtered, p)
		}
	}
	if filtered == nil {
		filtered = []types.Project{}
	}
	writeJSON(w, http.StatusOK, filtered)
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req struct {
		OrgID string `json:"org_id"`
		Name  string `json:"name"`
		Slug  string `json:"slug"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if !s.Auth.RBAC.Enforce(claims, req.OrgID, "*", "*", "project/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	p, err := s.Org.CreateProject(r.Context(), req.OrgID, req.Name, req.Slug)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	// Create default production environment automatically
	_, _ = s.Org.CreateEnvironment(r.Context(), p.ID, "production", "production")
	writeJSON(w, http.StatusCreated, p)
}

func (s *Server) handleListEnvs(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	projectID := r.URL.Query().Get("project_id")
	if projectID != "" {
		p, err := s.Store.GetProject(r.Context(), projectID)
		if err != nil {
			writeError(w, http.StatusNotFound, "project not found")
			return
		}
		if !s.Auth.RBAC.Enforce(claims, p.OrgID, p.ID, "*", "stack/*", "read") {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
	}
	envs, err := s.Org.ListEnvironments(r.Context(), projectID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if envs == nil {
		envs = []types.Environment{}
	}
	writeJSON(w, http.StatusOK, envs)
}

func (s *Server) handleCreateEnv(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req struct {
		ProjectID string `json:"project_id"`
		Name      string `json:"name"`
		Slug      string `json:"slug"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	p, err := s.Store.GetProject(r.Context(), req.ProjectID)
	if err != nil {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	if !s.Auth.RBAC.Enforce(claims, p.OrgID, p.ID, "*", "env/*", "write") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	e, err := s.Org.CreateEnvironment(r.Context(), req.ProjectID, req.Name, req.Slug)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, e)
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	if !claims.IsSuperAdmin {
		writeError(w, http.StatusForbidden, "superadmin required")
		return
	}
	users, err := s.Store.ListUsers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	bindings, _ := s.Store.ListRoleBindings(r.Context(), "")
	writeJSON(w, http.StatusOK, map[string]any{"users": users, "bindings": bindings})
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	if !claims.IsSuperAdmin {
		writeError(w, http.StatusForbidden, "superadmin required")
		return
	}
	var req struct {
		Email       string `json:"email"`
		DisplayName string `json:"display_name"`
		Password    string `json:"password"`
		OrgID       string `json:"org_id"`
		Role        string `json:"role"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	hash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	u := &db.User{
		Email:        strings.ToLower(strings.TrimSpace(req.Email)),
		DisplayName:  req.DisplayName,
		PasswordHash: hash,
		IsSuperAdmin: req.Role == "superadmin",
	}
	if err := s.Store.CreateUser(r.Context(), u); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.OrgID != "" && req.Role != "" {
		_ = s.Store.UpsertRoleBinding(r.Context(), &db.RoleBinding{
			UserID:    u.ID,
			OrgID:     req.OrgID,
			ProjectID: "*",
			EnvID:     "*",
			Role:      req.Role,
		})
		_ = s.Auth.RBAC.Reload(r.Context())
	}
	writeJSON(w, http.StatusCreated, u)
}

func (s *Server) handleUpsertRoleBinding(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	if !claims.IsSuperAdmin {
		writeError(w, http.StatusForbidden, "superadmin required")
		return
	}
	var rb db.RoleBinding
	if err := decodeJSON(r, &rb); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if rb.ProjectID == "" {
		rb.ProjectID = "*"
	}
	if rb.EnvID == "" {
		rb.EnvID = "*"
	}
	if err := s.Store.UpsertRoleBinding(r.Context(), &rb); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = s.Auth.RBAC.Reload(r.Context())
	writeJSON(w, http.StatusOK, rb)
}

func (s *Server) handleListStacks(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	envID := r.URL.Query().Get("env_id")
	stacks, err := s.Store.ListStacks(r.Context(), envID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var visible []types.Stack
	for _, st := range stacks {
		if ok, _, _ := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, st.ID, "read"); ok {
			visible = append(visible, st)
		}
	}
	if visible == nil {
		visible = []types.Stack{}
	}
	writeJSON(w, http.StatusOK, visible)
}

func (s *Server) handleSaveStack(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req struct {
		EnvID           string           `json:"env_id"`
		NodeID          string           `json:"node_id"`
		ProjectSlug     string           `json:"project_slug"`
		Name            string           `json:"name"`
		ProxyDriver     string           `json:"proxy_driver"`
		RolloutStrategy string           `json:"rollout_strategy"`
		Files           types.StackFiles `json:"files"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if err := security.ValidateName("project", req.ProjectSlug); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := security.ValidateName("stack", req.Name); err != nil {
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
	if req.Files.ComposeFilename == "" {
		req.Files.ComposeFilename = "compose.yaml"
	}
	diskPath, err := s.WriteStackFiles(r.Context(), req.NodeID, req.ProjectSlug, req.Name, req.Files)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	st := &types.Stack{
		ID:              db.NewID(),
		EnvID:           req.EnvID,
		NodeID:          req.NodeID,
		Name:            req.Name,
		ProjectSlug:     req.ProjectSlug,
		DiskPath:        diskPath,
		ProxyDriver:     req.ProxyDriver,
		RolloutStrategy: req.RolloutStrategy,
		Status:          "saved",
	}
	if err := s.Store.UpsertStack(r.Context(), st); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: orgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "stack.create", ResourceType: "stack", ResourceID: st.ID,
		DiffText: s.Vault.Redactor().Redact(audit.ComputeLineDiff("", req.Files.ComposeYAML)),
	})
	s.getLogBroker("stack:"+st.ID).Publish("system", fmt.Sprintf("File-First stack saved at %s", diskPath))
	writeJSON(w, http.StatusCreated, st)
}

func (s *Server) handleGetStack(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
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
	var readOut struct {
		Files    types.StackFiles `json:"files"`
		DiskPath string           `json:"disk_path"`
	}
	_ = s.callAgent(r.Context(), st.NodeID, "fs.read_stack", map[string]string{
		"project": st.ProjectSlug,
		"stack":   st.Name,
	}, &readOut)

	writeJSON(w, http.StatusOK, map[string]any{
		"stack": st,
		"files": readOut.Files,
	})
}

func (s *Server) handleUpdateStack(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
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
	var req struct {
		Files types.StackFiles `json:"files"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	var prevOut struct {
		Files types.StackFiles `json:"files"`
	}
	_ = s.callAgent(r.Context(), st.NodeID, "fs.read_stack", map[string]string{"project": st.ProjectSlug, "stack": st.Name}, &prevOut)

	diskPath, err := s.WriteStackFiles(r.Context(), st.NodeID, st.ProjectSlug, st.Name, req.Files)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	st.DiskPath = diskPath
	_ = s.Store.UpsertStack(r.Context(), st)
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: orgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "stack.update", ResourceType: "stack", ResourceID: st.ID,
		DiffText: s.Vault.Redactor().Redact(audit.ComputeLineDiff(prevOut.Files.ComposeYAML, req.Files.ComposeYAML)),
	})
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleDeleteStack(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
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
	st, _ := s.Store.GetStack(r.Context(), id)
	// Never remove user bind-mount data directories automatically!
	_ = s.callAgent(r.Context(), st.NodeID, "compose.down", map[string]any{
		"options":        composeclient.DeployOptions{StackDir: st.DiskPath, ProjectName: st.Name},
		"remove_volumes": false,
	}, nil)
	_ = s.callAgent(r.Context(), st.NodeID, "fs.delete_stack", map[string]any{
		"project":    st.ProjectSlug,
		"stack":      st.Name,
		"remove_dir": false,
	}, nil)
	_ = s.Store.DeleteStackRecord(r.Context(), id)
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: orgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "stack.delete", ResourceType: "stack", ResourceID: id,
	})
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleResolvedPreview(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	id := r.PathValue("id")
	ok, _, err := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, id, "read")
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	st, err := s.Store.GetStack(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "stack not found")
		return
	}
	var res types.ResolvedComposeResult
	if err := s.callAgent(r.Context(), st.NodeID, "compose.config_resolved", composeclient.DeployOptions{
		StackDir:    st.DiskPath,
		ProjectName: st.Name,
	}, &res); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleStackAction(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	id := r.PathValue("id")
	ok, orgID, err := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, id, "deploy")
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	st, err := s.Store.GetStack(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "stack not found")
		return
	}
	var req struct {
		Action string `json:"action"` // up, down, pull, restart
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	job, err := s.Queue.Enqueue(r.Context(), queue.EnqueueRequest{
		ServerPartition: st.NodeID,
		ServiceFIFOKey:  st.NodeID + ":" + st.ID,
		JobType:         "stack_" + req.Action,
		Payload: map[string]string{
			"stack_id": id,
			"action":   req.Action,
		},
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.getLogBroker("stack:"+id).Publish("system", fmt.Sprintf("Queued job %s (%s) on node %s", job.ID, req.Action, st.NodeID))
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: orgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "stack." + req.Action, ResourceType: "stack", ResourceID: id,
	})
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) handleStackLogsSSE(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	id := r.PathValue("id")
	ok, _, err := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, id, "read")
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	s.getLogBroker("stack:"+id).ServeSSE(w, r)
}

func (s *Server) handleDiscoverStacks(w http.ResponseWriter, r *http.Request, _ *auth.Claims) {
	nodeID := r.URL.Query().Get("node_id")
	if nodeID == "" {
		nodeID = "local-node"
	}
	var diskStacks []securefs.DiskStackRef
	_ = s.callAgent(r.Context(), nodeID, "fs.scan_stacks", struct{}{}, &diskStacks)
	var cliStacks []types.Stack
	_ = s.callAgent(r.Context(), nodeID, "docker.discover_cli_stacks", struct{}{}, &cliStacks)
	writeJSON(w, http.StatusOK, map[string]any{
		"disk_stacks": diskStacks,
		"cli_stacks":  cliStacks,
	})
}

func (s *Server) handleAdoptCLIStack(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req struct {
		EnvID       string `json:"env_id"`
		NodeID      string `json:"node_id"`
		ProjectSlug string `json:"project_slug"`
		Name        string `json:"name"`
		DiskPath    string `json:"disk_path"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if err := security.ValidateName("project", req.ProjectSlug); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := security.ValidateName("stack", req.Name); err != nil {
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
	if req.NodeID == "" {
		req.NodeID = "local-node"
	}
	st := &types.Stack{
		ID:             db.NewID(),
		EnvID:          req.EnvID,
		NodeID:         req.NodeID,
		Name:           req.Name,
		ProjectSlug:    req.ProjectSlug,
		DiskPath:       req.DiskPath,
		Status:         "running",
		AdoptedFromCLI: true,
	}
	if err := s.Store.UpsertStack(r.Context(), st); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, st)
}

func (s *Server) handleContainerLogsSSE(w http.ResponseWriter, r *http.Request, _ *auth.Claims) {
	cid := r.PathValue("id")
	broker := s.getLogBroker("ctr:" + cid)
	if eng, err := s.activeEngine(); err == nil {
		go func() {
			rc, hasTTY, lerr := eng.ContainerLogs(r.Context(), cid, true, "100")
			if lerr != nil {
				broker.Publish("stderr", lerr.Error())
				return
			}
			defer rc.Close()
			_ = streammux.DemuxLogs(r.Context(), rc, hasTTY, s.Vault.Redactor(), func(ev rpc.LogEvent) {
				broker.Publish(ev.Stream, ev.Line)
			})
		}()
	}
	broker.ServeSSE(w, r)
}

func (s *Server) handleContainerTerminalWS(w http.ResponseWriter, r *http.Request, _ *auth.Claims) {
	cid := r.PathValue("id")
	eng, err := s.activeEngine()
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	execID, ptyConn, err := eng.ExecAttach(r.Context(), cid, []string{"/bin/sh"}, 120, 36)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	_ = streammux.BridgeWebSocketPTY(r.Context(), w, r, ptyConn, func(cols, rows uint) error {
		return eng.ExecResize(r.Context(), execID, cols, rows)
	})
}
