package api

import (
	"context"
	"crypto/subtle"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/kingpac-dev/compose-seaport/internal/agent/composeclient"
	"github.com/kingpac-dev/compose-seaport/internal/agent/securefs"
	"github.com/kingpac-dev/compose-seaport/internal/agent/streammux"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/audit"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/auth"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/endpoints"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/gitops"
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
		"version": "2.0.0",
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
	auth.SetSessionCookie(w, tok, isSecureRequest(r), auth.DefaultSessionTTL)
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
	limitKey := clientIP(r) + "|" + strings.ToLower(strings.TrimSpace(req.Email))
	now := time.Now()
	if s.loginLimiter != nil {
		if ok, retryAfter := s.loginLimiter.Allow(limitKey, now); !ok {
			w.Header().Set("Retry-After", fmt.Sprintf("%d", retryAfter))
			writeError(w, http.StatusTooManyRequests, "too many failed login attempts, retry later")
			return
		}
	}
	u, tok, err := s.Auth.Login(r.Context(), req.Email, req.Password)
	if err != nil {
		if s.loginLimiter != nil {
			s.loginLimiter.RecordFailure(limitKey, now)
		}
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	if s.loginLimiter != nil {
		s.loginLimiter.Reset(limitKey)
	}
	auth.SetSessionCookie(w, tok, isSecureRequest(r), auth.DefaultSessionTTL)
	writeJSON(w, http.StatusOK, map[string]any{"user": u, "token": tok})
}

func (s *Server) handleLogout(w http.ResponseWriter, _ *http.Request) {
	auth.ClearSessionCookie(w)
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged_out"})
}

func (s *Server) handleMe(w http.ResponseWriter, _ *http.Request, claims *auth.Claims) {
	writeJSON(w, http.StatusOK, claims)
}

func (s *Server) handleOIDCLogin(w http.ResponseWriter, r *http.Request) {
	u, state, err := s.Auth.OIDC.AuthCodeURL()
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "seaport_oidc_state",
		Value:    state,
		Path:     "/",
		HttpOnly: true,
		Secure:   isSecureRequest(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   600,
	})
	writeJSON(w, http.StatusOK, map[string]string{"redirect_url": u})
}

func (s *Server) handleOIDCCallback(w http.ResponseWriter, r *http.Request) {
	code := r.URL.Query().Get("code")
	state := r.URL.Query().Get("state")
	if code == "" || state == "" {
		writeError(w, http.StatusBadRequest, "missing code or state")
		return
	}
	stCookie, err := r.Cookie("seaport_oidc_state")
	http.SetCookie(w, &http.Cookie{
		Name:     "seaport_oidc_state",
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		MaxAge:   -1,
	})
	if err != nil || len(stCookie.Value) == 0 || subtle.ConstantTimeCompare([]byte(stCookie.Value), []byte(state)) != 1 {
		writeError(w, http.StatusBadRequest, "invalid or missing OIDC state")
		return
	}

	sub, email, emailVerified, name, err := s.Auth.OIDC.Exchange(r.Context(), code)
	if err != nil {
		writeError(w, http.StatusUnauthorized, err.Error())
		return
	}
	cleanEmail := strings.ToLower(strings.TrimSpace(email))
	if cleanEmail == "" || sub == "" {
		writeError(w, http.StatusUnauthorized, "oidc id_token missing subject or email")
		return
	}
	var u *db.User
	users, _ := s.Store.ListUsers(r.Context())
	for i := range users {
		if users[i].OIDCSubject != "" && users[i].OIDCSubject == sub {
			c := users[i]
			u = &c
			break
		}
	}
	if u == nil {
		if !emailVerified {
			writeError(w, http.StatusUnauthorized, "oidc email is not verified")
			return
		}
		existing, gerr := s.Store.GetUserByEmail(r.Context(), cleanEmail)
		if gerr == nil {
			u = existing
		} else {
			u = &db.User{
				Email:        cleanEmail,
				DisplayName:  name,
				PasswordHash: "oidc-only",
				OIDCSubject:  sub,
			}
			if cerr := s.Store.CreateUser(r.Context(), u); cerr != nil {
				writeError(w, http.StatusInternalServerError, cerr.Error())
				return
			}
		}
	}
	tok, err := s.Auth.IssueSessionForUser(u)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	auth.SetSessionCookie(w, tok, isSecureRequest(r), auth.DefaultSessionTTL)
	http.Redirect(w, r, "/", http.StatusFound)
}

func (s *Server) handleListOrgs(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgs, err := s.Org.ListOrganizations(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	allowed := []types.Organization{}
	for _, o := range orgs {
		if s.Auth.RBAC.HasAnyOrgRole(r.Context(), claims, o.ID) ||
			s.Auth.RBAC.Enforce(claims, o.ID, "*", "*", "project/*", "read") ||
			s.Auth.RBAC.Enforce(claims, o.ID, "*", "*", "stack/*", "read") {
			allowed = append(allowed, o)
		}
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
	if orgID != "" && !s.Auth.RBAC.HasAnyOrgRole(r.Context(), claims, orgID) && !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "project/*", "read") {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	projs, err := s.Org.ListProjects(r.Context(), orgID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	filtered := []types.Project{}
	for _, p := range projs {
		if s.Auth.RBAC.Enforce(claims, p.OrgID, p.ID, "*", "stack/*", "read") || s.Auth.RBAC.Enforce(claims, p.OrgID, p.ID, "*", "project/*", "read") {
			filtered = append(filtered, p)
		} else if envs, eerr := s.Org.ListEnvironments(r.Context(), p.ID); eerr == nil {
			for _, en := range envs {
				if s.Auth.RBAC.Enforce(claims, p.OrgID, p.ID, en.ID, "stack/*", "read") {
					filtered = append(filtered, p)
					break
				}
			}
		}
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
			envs, err := s.Org.ListEnvironments(r.Context(), projectID)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}
			visible := []types.Environment{}
			for _, en := range envs {
				if s.Auth.RBAC.Enforce(claims, p.OrgID, p.ID, en.ID, "stack/*", "read") {
					visible = append(visible, en)
				}
			}
			if len(visible) == 0 {
				writeError(w, http.StatusForbidden, "forbidden")
				return
			}
			writeJSON(w, http.StatusOK, visible)
			return
		}
	}
	envs, err := s.Org.ListEnvironments(r.Context(), projectID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	visible := []types.Environment{}
	for _, en := range envs {
		if orgID, projID, gerr := s.Store.GetEnvironmentScope(r.Context(), en.ID); gerr == nil {
			if s.Auth.RBAC.Enforce(claims, orgID, projID, en.ID, "stack/*", "read") {
				visible = append(visible, en)
			}
		}
	}
	writeJSON(w, http.StatusOK, visible)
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
	if users == nil {
		users = []db.User{}
	}
	bindings, _ := s.Store.ListRoleBindings(r.Context(), "")
	if bindings == nil {
		bindings = []db.RoleBinding{}
	}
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
	if req.Role != "" && !auth.ValidRoles[req.Role] {
		writeError(w, http.StatusBadRequest, "invalid role (must be superadmin, org_admin, developer, or viewer)")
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
	if !auth.ValidRoles[rb.Role] {
		writeError(w, http.StatusBadRequest, "invalid role (must be superadmin, org_admin, developer, or viewer)")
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
	orgID := strings.TrimSpace(r.URL.Query().Get("org_id"))
	if orgID != "" && !claims.IsSuperAdmin && !s.Auth.RBAC.HasAnyOrgRole(r.Context(), claims, orgID) {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	envID := r.URL.Query().Get("env_id")
	stacks, err := s.Store.ListStacks(r.Context(), envID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	previews := map[string]gitops.StackPreview{}
	if s.GitOps != nil {
		if links, lerr := s.GitOps.ListPreviews(r.Context(), ""); lerr == nil {
			for _, link := range links {
				previews[link.StackID] = link
			}
		}
	}
	visible := make([]types.Stack, 0, len(stacks))
	for _, st := range stacks {
		if ok, stOrgID, _ := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, st.ID, "read"); ok {
			if orgID != "" && stOrgID != orgID {
				continue
			}
			if link, isPreview := previews[st.ID]; isPreview {
				st.PreviewOf, st.PreviewPR = link.ParentStackID, link.PRNumber
			}
			visible = append(visible, st)
		}
	}
	writeJSON(w, http.StatusOK, visible)
}

// checkStackOverwrite guards every create/adopt path that upserts by (node, name): a stack in another environment
// always conflicts, and one in the same environment may only be replaced by callers allowed to write it.
func (s *Server) checkStackOverwrite(ctx context.Context, claims *auth.Claims, nodeID, name, envID string, createOnly bool) (int, error) {
	existing, err := s.Store.ListStacks(ctx, "")
	if err != nil {
		return http.StatusInternalServerError, err
	}
	for _, ex := range existing {
		if ex.NodeID != nodeID || !strings.EqualFold(ex.Name, name) {
			continue
		}
		if ex.EnvID != envID {
			return http.StatusConflict, fmt.Errorf("stack %q already exists on node %s in another environment", name, nodeID)
		}
		if createOnly {
			return http.StatusConflict, fmt.Errorf("stack %q already exists on node %s", name, nodeID)
		}
		ok, _, aerr := s.Auth.RBAC.AuthorizeStack(ctx, claims, ex.ID, "write")
		if aerr != nil || !ok {
			return http.StatusForbidden, fmt.Errorf("forbidden")
		}
	}
	return http.StatusOK, nil
}

// parseStackAccessMode validates the requested access mode; only administrators may create administrators-only stacks.
func (s *Server) parseStackAccessMode(raw string, claims *auth.Claims, orgID, projID, envID string) (string, int, error) {
	switch mode := strings.ToLower(strings.TrimSpace(raw)); mode {
	case "", "restricted":
		return "restricted", http.StatusOK, nil
	case "administrators":
		if !s.Auth.RBAC.CanAdministerStacks(claims, orgID, projID, envID) {
			return "", http.StatusForbidden, fmt.Errorf("access_mode administrators requires the org_admin or superadmin role")
		}
		return mode, http.StatusOK, nil
	default:
		return "", http.StatusBadRequest, fmt.Errorf("unsupported access_mode %q", raw)
	}
}

// enqueueInitialDeploy queues the first "up" for a newly created stack.
func (s *Server) enqueueInitialDeploy(ctx context.Context, st *types.Stack) (jobID, deployErr string) {
	job, err := s.Queue.Enqueue(ctx, queue.EnqueueRequest{
		ServerPartition: st.NodeID,
		ServiceFIFOKey:  st.NodeID + ":" + st.ID,
		JobType:         "stack_up",
		Payload:         map[string]string{"stack_id": st.ID, "action": "up"},
	})
	if err != nil {
		msg := fmt.Sprintf("queue initial deploy: %v", err)
		s.getLogBroker("stack:"+st.ID).Publish("stderr", msg)
		return "", msg
	}
	s.getLogBroker("stack:"+st.ID).Publish("system", fmt.Sprintf("Queued initial deploy job %s on node %s", job.ID, st.NodeID))
	return job.ID, ""
}

func (s *Server) handleSaveStack(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req struct {
		EnvID           string           `json:"env_id"`
		NodeID          string           `json:"node_id"`
		ProjectSlug     string           `json:"project_slug"`
		Name            string           `json:"name"`
		ProxyDriver     string           `json:"proxy_driver"`
		RolloutStrategy string           `json:"rollout_strategy"`
		BuildMethod     string           `json:"build_method"`
		DeployNow       bool             `json:"deploy_now"`
		AccessMode      string           `json:"access_mode"`
		CreateOnly      bool             `json:"create_only"`
		Files           types.StackFiles `json:"files"`
		Git             *struct {
			RepoURL         string   `json:"repo_url"`
			Reference       string   `json:"reference"`
			ComposePath     string   `json:"compose_path"`
			AdditionalPaths []string `json:"additional_paths"`
			AuthEnabled     bool     `json:"auth_enabled"`
			AuthUsername    string   `json:"auth_username"`
			AuthPassword    string   `json:"auth_password"`
			SkipTLSVerify   bool     `json:"skip_tls_verify"`
			GitOpsUpdates   bool     `json:"gitops_updates"`
			WebhookSecret   string   `json:"webhook_secret"`
		} `json:"git,omitempty"`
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
	buildMethod := strings.ToLower(strings.TrimSpace(req.BuildMethod))
	if buildMethod == "" {
		buildMethod = "web_editor"
	}
	switch buildMethod {
	case "web_editor", "upload", "git_repository", "custom_template":
	default:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("unsupported build_method %q", req.BuildMethod))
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
	accessMode, status, err := s.parseStackAccessMode(req.AccessMode, claims, orgID, projID, req.EnvID)
	if err != nil {
		writeError(w, status, err.Error())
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
	if req.DeployNow {
		if n, nerr := s.Store.GetNode(r.Context(), req.NodeID); nerr == nil && n != nil && n.Status == "maintenance" {
			writeError(w, http.StatusConflict, "target node is in maintenance mode; resume node before deploying")
			return
		}
	}
	if status, err := s.checkStackOverwrite(r.Context(), claims, req.NodeID, req.Name, req.EnvID, req.CreateOnly); err != nil {
		writeError(w, status, err.Error())
		return
	}

	var gitRepoURL, gitBranch, commitSHA, gitComposePath, repoEnv string
	var watchPaths []string
	if buildMethod == "git_repository" {
		if req.Git == nil || strings.TrimSpace(req.Git.RepoURL) == "" {
			writeError(w, http.StatusBadRequest, "git.repo_url is required when build_method is git_repository")
			return
		}
		if u, uerr := url.Parse(strings.TrimSpace(req.Git.RepoURL)); uerr == nil && u.User != nil {
			writeError(w, http.StatusBadRequest, "repository url must not contain credentials; use git authentication instead")
			return
		}
		if err := security.ValidateExternalURL(req.Git.RepoURL, s.Cfg.AllowPrivateURLs); err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid git repository url: %v", err))
			return
		}
		if req.Git.AuthPassword != "" {
			s.Vault.Redactor().Add(req.Git.AuthPassword)
		}
		if req.Git.WebhookSecret != "" {
			s.Vault.Redactor().Add(req.Git.WebhookSecret)
		}
		fetchCtx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		fetchRes, ferr := gitops.FetchRepoCompose(fetchCtx, gitops.FetchOptions{
			RepoURL:         req.Git.RepoURL,
			Reference:       req.Git.Reference,
			ComposePath:     req.Git.ComposePath,
			AdditionalPaths: req.Git.AdditionalPaths,
			AuthEnabled:     req.Git.AuthEnabled,
			AuthUsername:    req.Git.AuthUsername,
			AuthPassword:    req.Git.AuthPassword,
			SkipTLSVerify:   req.Git.SkipTLSVerify,
		}, s.Vault.Redactor())
		if ferr != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("fetch git repository: %v", ferr))
			return
		}
		req.Files.ComposeFilename = fetchRes.ComposeFilename
		req.Files.ComposeYAML = fetchRes.ComposeYAML
		repoEnv = fetchRes.DotEnv
		req.Files.DotEnv = gitops.MergeDotEnv(repoEnv, req.Files.DotEnv)
		gitRepoURL = strings.TrimSpace(req.Git.RepoURL)
		gitBranch = fetchRes.Branch
		commitSHA = fetchRes.CommitSHA
		gitComposePath = fetchRes.ComposePath
		watchPaths = fetchRes.WatchPaths
	}

	if err := security.ValidateComposeSecurity(req.Files.ComposeYAML, claims.IsSuperAdmin); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
		return
	}
	if req.Files.ComposeFilename == "" {
		req.Files.ComposeFilename = "compose.yaml"
	}
	diskPath, err := s.WriteStackFiles(r.Context(), req.NodeID, req.ProjectSlug, req.Name, req.Files)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	newID := db.NewID()
	st := &types.Stack{
		ID:              newID,
		EnvID:           req.EnvID,
		NodeID:          req.NodeID,
		Name:            req.Name,
		ProjectSlug:     req.ProjectSlug,
		DiskPath:        diskPath,
		GitRepoURL:      gitRepoURL,
		GitBranch:       gitBranch,
		WatchPaths:      watchPaths,
		ProxyDriver:     req.ProxyDriver,
		RolloutStrategy: req.RolloutStrategy,
		Status:          "saved",
	}
	if err := s.Store.UpsertStack(r.Context(), st); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	revMsg := "Initial stack creation (" + buildMethod + ")"
	if commitSHA != "" && len(commitSHA) >= 7 {
		revMsg = fmt.Sprintf("Initial stack creation (git @ %s)", commitSHA[:7])
	}
	s.recordStackRevision(r.Context(), st.ID, claims.Email, revMsg, req.Files)

	var buildCfg *gitops.StackBuildConfig
	if s.GitOps != nil {
		cfg := &gitops.StackBuildConfig{
			StackID:     st.ID,
			BuildMethod: buildMethod,
			AccessMode:  accessMode,
		}
		var authPassPlain string
		if req.Git != nil && buildMethod == "git_repository" {
			ref := strings.TrimSpace(req.Git.Reference)
			if ref == "" && gitBranch != "" {
				ref = "refs/heads/" + gitBranch
			}
			cfg.RepoURL = gitRepoURL
			cfg.Reference = ref
			cfg.ComposePath = gitComposePath
			cfg.AdditionalPaths = req.Git.AdditionalPaths
			cfg.AuthEnabled = req.Git.AuthEnabled
			cfg.AuthUsername = strings.TrimSpace(req.Git.AuthUsername)
			cfg.SkipTLSVerify = req.Git.SkipTLSVerify
			cfg.GitOpsUpdates = req.Git.GitOpsUpdates
			cfg.LastCommitSHA = commitSHA
			authPassPlain = req.Git.AuthPassword
		}
		// The build config carries the access mode and Git settings, so a stack must never go live without it.
		cfgErr := s.GitOps.UpsertStackBuildConfig(r.Context(), cfg, authPassPlain, s.Vault)
		if cfgErr == nil && buildMethod == "git_repository" {
			cfgErr = s.saveGitSourceForNewStack(r.Context(), st.ID, gitRepoURL, gitBranch, watchPaths, req.Git.WebhookSecret, repoEnv)
		}
		if cfgErr != nil {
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
		Action: "stack.create", ResourceType: "stack", ResourceID: st.ID,
		DiffText: s.Vault.Redactor().Redact(audit.ComputeLineDiff("", req.Files.ComposeYAML)),
	})
	s.getLogBroker("stack:"+st.ID).Publish("system", fmt.Sprintf("File-First stack saved at %s (method=%s)", diskPath, buildMethod))
	writeJSON(w, http.StatusCreated, struct {
		*types.Stack
		BuildMethod string                   `json:"build_method,omitempty"`
		CommitSHA   string                   `json:"commit_sha,omitempty"`
		JobID       string                   `json:"job_id,omitempty"`
		DeployError string                   `json:"deploy_error,omitempty"`
		BuildConfig *gitops.StackBuildConfig `json:"build_config,omitempty"`
	}{
		Stack:       st,
		BuildMethod: buildMethod,
		CommitSHA:   commitSHA,
		JobID:       jobID,
		DeployError: deployErr,
		BuildConfig: buildCfg,
	})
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
	readErr := s.callAgent(r.Context(), st.NodeID, "fs.read_stack", map[string]string{
		"project": st.ProjectSlug,
		"stack":   st.Name,
	}, &readOut)

	if link := s.previewLink(r.Context(), st.ID); link != nil {
		st.PreviewOf, st.PreviewPR = link.ParentStackID, link.PRNumber
	}
	resp := map[string]any{
		"stack": st,
		"files": readOut.Files,
	}
	if s.GitOps != nil {
		if bcfg, _, berr := s.GitOps.GetStackBuildConfig(r.Context(), st.ID); berr == nil && bcfg != nil {
			resp["build_config"] = bcfg
		}
	}
	if readErr != nil {
		resp["read_error"] = readErr.Error()
	}
	writeJSON(w, http.StatusOK, resp)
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
	if err := security.ValidateComposeSecurity(req.Files.ComposeYAML, claims.IsSuperAdmin); err != nil {
		writeError(w, http.StatusForbidden, err.Error())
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
	s.recordStackRevision(r.Context(), st.ID, claims.Email, "Manual save", req.Files)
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
	st, err := s.Store.GetStack(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "stack not found")
		return
	}
	if s.previewLink(r.Context(), id) != nil {
		// A preview owns everything under its project name, so it is removed completely, volumes included.
		if err := s.removePreviewStack(r.Context(), st); err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		_ = s.Audit.Record(r.Context(), types.AuditLog{
			OrgID: orgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
			Action: "stack.delete", ResourceType: "stack", ResourceID: id,
		})
		writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
		return
	}
	// Pull request previews of this stack cannot outlive it.
	if err := s.removePreviewsOf(r.Context(), id); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	// Never remove user bind-mount data directories automatically!
	_ = s.callAgent(r.Context(), st.NodeID, "compose.down", map[string]any{
		"options":        composeclient.DeployOptions{StackDir: st.DiskPath, ProjectName: st.Name},
		"remove_volumes": false,
	}, nil)
	if err := s.callAgent(r.Context(), st.NodeID, "fs.delete_stack", map[string]any{
		"project":    st.ProjectSlug,
		"stack":      st.Name,
		"remove_dir": false,
	}, nil); err != nil && !os.IsNotExist(err) {
		writeError(w, http.StatusBadGateway, fmt.Sprintf("delete stack files: %v", err))
		return
	}
	if err := s.Store.DeleteStackRecord(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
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
		Action string `json:"action"` // up, down, pull, restart, rollout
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
	if req.Action == "up" || req.Action == "rollout" || req.Action == "pull" {
		if n, nerr := s.Store.GetNode(r.Context(), st.NodeID); nerr == nil && n != nil && n.Status == "maintenance" {
			writeError(w, http.StatusConflict, "target node is in maintenance mode; resume node before deploying")
			return
		}
	}
	job, err := s.Queue.Enqueue(r.Context(), queue.EnqueueRequest{
		ServerPartition: st.NodeID,
		ServiceFIFOKey:  s.stackFIFOKey(r.Context(), st),
		JobType:         "stack_" + req.Action,
		Payload: map[string]string{
			"stack_id": id,
			"action":   req.Action,
		},
		MaxAttempts: stackActionAttempts(req.Action),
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

func (s *Server) handleListStackDeployments(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	id := r.PathValue("id")
	ok, _, err := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, id, "read")
	if err != nil || !ok {
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	rows, err := s.Store.Query(r.Context(),
		`SELECT id, stack_id, trigger_type, COALESCE(commit_sha,''), COALESCE(pr_number,0), status, COALESCE(logs_text,''), created_at, COALESCE(finished_at,0)
		 FROM deployments WHERE stack_id = ? ORDER BY created_at DESC LIMIT 50`, id,
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	defer rows.Close()
	out := []types.DeploymentItem{}
	for rows.Next() {
		var d types.DeploymentItem
		if err := rows.Scan(&d.ID, &d.StackID, &d.TriggerType, &d.CommitSHA, &d.PRNumber, &d.Status, &d.LogsText, &d.CreatedAt, &d.FinishedAt); err == nil {
			out = append(out, d)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleBuildStack(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	id := r.PathValue("id")
	ok, orgID, err := s.Auth.RBAC.AuthorizeStack(r.Context(), claims, id, "write")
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
		Builder     string `json:"builder"` // dockerfile, railpack, compose
		ImageTag    string `json:"image_tag"`
		Dockerfile  string `json:"dockerfile"`
		Push        bool   `json:"push"`
		ScanAfter   bool   `json:"scan_after"`
		BuildNodeID string `json:"build_node_id"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.Builder == "" {
		req.Builder = "dockerfile"
	}
	switch req.Builder {
	case "dockerfile", "railpack", "compose":
	default:
		writeError(w, http.StatusBadRequest, "builder must be dockerfile, railpack, or compose")
		return
	}
	if strings.TrimSpace(req.ImageTag) == "" {
		req.ImageTag = fmt.Sprintf("seaport/%s:latest", st.Name)
	}
	if strings.HasPrefix(req.ImageTag, "-") || strings.ContainsAny(req.ImageTag, " \t\r\n\x00") {
		writeError(w, http.StatusBadRequest, "invalid image_tag")
		return
	}

	targetNode := strings.TrimSpace(req.BuildNodeID)
	if targetNode != "" {
		if err := s.verifyNodeBelongsToOrg(r.Context(), orgID, targetNode, claims.IsSuperAdmin); err != nil {
			writeError(w, http.StatusForbidden, "build_node_id does not belong to organization")
			return
		}
	} else {
		// Prefer an online Zone 3 build or hybrid node in the same org, falling back to stack node
		if nodes, nerr := s.Store.ListNodes(r.Context(), orgID); nerr == nil {
			for _, n := range nodes {
				if (n.Role == "build" || n.Role == "hybrid") && n.Status == "online" {
					targetNode = n.ID
					break
				}
			}
		}
		if targetNode == "" {
			targetNode = st.NodeID
		}
	}
	if targetNode == "" {
		targetNode = "local-node"
	}

	job, err := s.Queue.Enqueue(r.Context(), queue.EnqueueRequest{
		ServerPartition: targetNode,
		ServiceFIFOKey:  targetNode + ":" + st.ID + ":build",
		JobType:         "build_image",
		Payload: map[string]any{
			"stack_id":      st.ID,
			"builder":       req.Builder,
			"image_tag":     strings.TrimSpace(req.ImageTag),
			"dockerfile":    strings.TrimSpace(req.Dockerfile),
			"push":          req.Push,
			"scan_after":    req.ScanAfter,
			"build_node_id": targetNode,
		},
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.getLogBroker("stack:"+id).Publish("system", fmt.Sprintf("Queued %s build (%s) on Zone 3 node %s", req.Builder, req.ImageTag, targetNode))
	_ = s.Audit.Record(r.Context(), types.AuditLog{
		OrgID: orgID, ActorUserID: claims.UserID, ActorEmail: claims.Email, ActorIP: clientIP(r),
		Action: "stack.build", ResourceType: "stack", ResourceID: id,
	})
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) handleDiscoverStacks(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	orgID := s.resolveDefaultOrgIDForClaims(r, claims)
	nodeID := r.URL.Query().Get("node_id")
	endpointID := r.URL.Query().Get("endpoint_id")

	var targetEp *types.Endpoint
	if endpointID != "" {
		ep, ok, err := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, endpointID, "read")
		if endpoints.ParseErrIsNotFound(err) {
			writeError(w, http.StatusNotFound, "endpoint not found")
			return
		}
		if err != nil || !ok {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
		targetEp = ep
		orgID = ep.OrgID
		if ep.NodeID != "" {
			nodeID = ep.NodeID
		}
	} else {
		if orgID == "" || (!s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "stack/*", "read") && !s.Auth.RBAC.Enforce(claims, orgID, "*", "*", "endpoint/*", "read")) {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
		if nodeID != "" {
			if err := s.verifyNodeBelongsToOrg(r.Context(), orgID, nodeID, claims.IsSuperAdmin); err != nil {
				writeError(w, http.StatusForbidden, err.Error())
				return
			}
		}
		if eps, err := s.Endpoints.ListEndpoints(r.Context(), endpoints.ListFilter{OrgID: orgID}); err == nil && len(eps) > 0 {
			for i := range eps {
				if eps[i].Name == "local" || eps[i].ConnectMode == "socket" {
					targetEp = &eps[i]
					break
				}
			}
			if targetEp == nil {
				targetEp = &eps[0]
			}
			if nodeID == "" && targetEp.NodeID != "" {
				nodeID = targetEp.NodeID
			}
		}
	}
	if nodeID == "" {
		nodeID = "local-node"
	}

	var diskStacks []securefs.DiskStackRef
	if targetEp == nil || targetEp.PortainerConnID == "" {
		_ = s.callAgent(r.Context(), nodeID, "fs.scan_stacks", struct{}{}, &diskStacks)
	}
	if diskStacks == nil {
		diskStacks = []securefs.DiskStackRef{}
	}

	discovered, err := s.Endpoints.DiscoverStacksForEndpoint(r.Context(), orgID, targetEp)
	if err != nil {
		discovered = []types.DiscoveredStack{}
	}

	cliStacks := make([]types.Stack, 0, len(discovered))
	for _, ds := range discovered {
		cliStacks = append(cliStacks, types.Stack{
			ID:             ds.ManagedStackID,
			Name:           ds.Name,
			DiskPath:       ds.DiskPath,
			Status:         ds.Status,
			AdoptedFromCLI: true,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"disk_stacks":       diskStacks,
		"cli_stacks":        cliStacks,
		"discovered_stacks": discovered,
	})
}

type adoptCLIRequest struct {
	EnvID            string `json:"env_id"`
	NodeID           string `json:"node_id"`
	EndpointID       string `json:"endpoint_id"`
	ProjectSlug      string `json:"project_slug"`
	Name             string `json:"name"`
	DiskPath         string `json:"disk_path"`
	ConfigFiles      string `json:"config_files"`
	PortainerConnID  string `json:"portainer_conn_id"`
	PortainerStackID int    `json:"portainer_stack_id"`
}

func (s *Server) handleAdoptCLIStack(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req adoptCLIRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.ProjectSlug == "" {
		req.ProjectSlug = "default"
	}
	if err := security.ValidateName("project", req.ProjectSlug); err != nil {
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
	var ep *types.Endpoint
	if req.EndpointID != "" {
		found, ok, aerr := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, req.EndpointID, "read")
		if aerr != nil || !ok {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
		ep = found
	}
	st, err := s.adoptExternalStack(r.Context(), orgID, ep, req, claims)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, st)
}

func (s *Server) handleAdoptAllCLIStacks(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	var req struct {
		OrgID       string `json:"org_id"`
		EnvID       string `json:"env_id"`
		EndpointID  string `json:"endpoint_id"`
		ProjectSlug string `json:"project_slug"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json")
		return
	}
	if req.ProjectSlug == "" {
		req.ProjectSlug = "default"
	}
	if err := security.ValidateName("project", req.ProjectSlug); err != nil {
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

	var ep *types.Endpoint
	if req.EndpointID != "" {
		found, ok, aerr := s.Endpoints.AuthorizeEndpoint(r.Context(), claims, s.Auth.RBAC, req.EndpointID, "read")
		if aerr != nil || !ok {
			writeError(w, http.StatusForbidden, "forbidden")
			return
		}
		ep = found
	} else if eps, err := s.Endpoints.ListEndpoints(r.Context(), endpoints.ListFilter{OrgID: orgID}); err == nil && len(eps) > 0 {
		for i := range eps {
			if eps[i].Name == "local" || eps[i].ConnectMode == "socket" {
				ep = &eps[i]
				break
			}
		}
		if ep == nil {
			ep = &eps[0]
		}
	}

	discovered, err := s.Endpoints.DiscoverStacksForEndpoint(r.Context(), orgID, ep)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	adopted := make([]types.Stack, 0)
	for _, ds := range discovered {
		if ds.Managed {
			continue
		}
		st, err := s.adoptExternalStack(r.Context(), orgID, ep, adoptCLIRequest{
			EnvID:            req.EnvID,
			EndpointID:       ds.EndpointID,
			ProjectSlug:      req.ProjectSlug,
			Name:             ds.Name,
			DiskPath:         ds.DiskPath,
			ConfigFiles:      ds.ConfigFiles,
			PortainerConnID:  ds.PortainerConnID,
			PortainerStackID: ds.PortainerStackID,
		}, claims)
		if err == nil {
			adopted = append(adopted, *st)
		}
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"adopted": len(adopted),
		"stacks":  adopted,
	})
}

func (s *Server) adoptExternalStack(ctx context.Context, orgID string, ep *types.Endpoint, req adoptCLIRequest, claims *auth.Claims) (*types.Stack, error) {
	slug := slugifyStackName(req.Name)
	if err := security.ValidateName("stack", slug); err != nil {
		return nil, err
	}
	nodeID := req.NodeID
	if nodeID == "" && ep != nil && ep.NodeID != "" {
		nodeID = ep.NodeID
	}
	if nodeID == "" {
		nodeID = "local-node"
	}
	if err := s.verifyNodeBelongsToOrg(ctx, orgID, nodeID, claims.IsSuperAdmin); err != nil {
		return nil, err
	}
	if _, err := s.checkStackOverwrite(ctx, claims, nodeID, slug, req.EnvID, false); err != nil {
		return nil, err
	}

	files := types.StackFiles{ComposeFilename: "compose.yaml"}

	// Priority 1: Portainer Stack YAML + Env
	if req.PortainerConnID != "" && req.PortainerStackID > 0 && s.Bridge != nil {
		if yamlContent, err := s.Bridge.GetStackFile(ctx, orgID, req.PortainerConnID, req.PortainerStackID); err == nil && strings.TrimSpace(yamlContent) != "" {
			files.ComposeYAML = yamlContent
			if pStacks, err := s.Bridge.ListStacks(ctx, orgID, req.PortainerConnID); err == nil {
				for _, ps := range pStacks {
					if ps.ID == req.PortainerStackID {
						var envLines []string
						for _, ev := range ps.Env {
							envLines = append(envLines, fmt.Sprintf("%s=%s", ev.Name, ev.Value))
						}
						if len(envLines) > 0 {
							files.DotEnv = strings.Join(envLines, "\n") + "\n"
						}
						break
					}
				}
			}
		}
	}

	// Priority 2: Confined stack files strictly within StacksDir
	if files.ComposeYAML == "" {
		files = s.tryReadConfinedStackFromDisk(req.DiskPath, req.ProjectSlug, slug)
	}

	// Priority 3: Synthesize valid compose.yaml from live container metadata so IDE is ready immediately
	if strings.TrimSpace(files.ComposeYAML) == "" {
		var ctrs []types.ContainerSummary
		if ep != nil {
			ctrs, _ = s.Endpoints.ListContainers(ctx, ep)
		} else if s.LocalAgent != nil && s.LocalAgent.Engine != nil {
			ctrs, _ = s.LocalAgent.Engine.ListContainers(ctx, true)
		}
		files.ComposeYAML = endpoints.BuildSyntheticComposeYAML(req.Name, ctrs)
	}
	if files.ComposeFilename == "" {
		files.ComposeFilename = "compose.yaml"
	}
	if err := security.ValidateComposeSecurity(files.ComposeYAML, claims.IsSuperAdmin); err != nil {
		return nil, err
	}

	diskPath, err := s.WriteStackFiles(ctx, nodeID, req.ProjectSlug, slug, files)
	if err != nil {
		return nil, err
	}

	st := &types.Stack{
		ID:             db.NewID(),
		EnvID:          req.EnvID,
		NodeID:         nodeID,
		Name:           slug,
		ProjectSlug:    req.ProjectSlug,
		DiskPath:       diskPath,
		Status:         "running",
		AdoptedFromCLI: true,
	}
	if err := s.Store.UpsertStack(ctx, st); err != nil {
		return nil, err
	}
	return st, nil
}

func slugifyStackName(raw string) string {
	var b strings.Builder
	for _, ch := range strings.ToLower(strings.TrimSpace(raw)) {
		if (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' {
			b.WriteRune(ch)
		} else if ch == ' ' || ch == '.' || ch == '/' {
			b.WriteRune('-')
		}
	}
	out := strings.Trim(b.String(), "-_")
	if len(out) > 62 {
		out = out[:62]
	}
	return out
}

func (s *Server) tryReadConfinedStackFromDisk(diskPath, projSlug, stackSlug string) types.StackFiles {
	var out types.StackFiles
	absRoot, err := filepath.Abs(s.Cfg.StacksDir)
	if err != nil || absRoot == "" {
		return out
	}
	targetDir := ""
	if diskPath != "" {
		if absTarget, err := filepath.Abs(diskPath); err == nil {
			rel, rerr := filepath.Rel(absRoot, absTarget)
			if rerr == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !strings.HasPrefix(rel, "..") {
				targetDir = absTarget
			}
		}
	}
	if targetDir == "" {
		if resolved, rerr := security.ResolveStackDir(absRoot, projSlug, stackSlug); rerr == nil {
			targetDir = resolved
		}
	}
	if targetDir == "" {
		return out
	}
	sfs, err := security.NewSafeStackFS(targetDir)
	if err != nil {
		return out
	}
	for _, fn := range []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"} {
		if b, rerr := sfs.ReadFile(fn); rerr == nil && len(b) > 0 {
			out.ComposeFilename = fn
			out.ComposeYAML = string(b)
			if envB, eerr := sfs.ReadFile(".env"); eerr == nil {
				out.DotEnv = string(envB)
			}
			return out
		}
	}
	return out
}

func (s *Server) handleContainerLogsSSE(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	ep, ok := s.authorizeResourceEndpoint(w, r, claims, r.URL.Query().Get("endpoint_id"), "read")
	if !ok {
		return
	}
	cid := r.PathValue("id")
	eng, owned, err := s.Endpoints.OpenEngineForEndpoint(r.Context(), ep)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if owned {
		defer eng.Close()
	}

	reqBroker := streammux.NewLogBroker(500, s.Vault.Redactor())
	ctx, cancel := context.WithCancel(r.Context())
	var wg sync.WaitGroup
	wg.Add(1)
	defer func() {
		cancel()
		wg.Wait()
	}()

	go func() {
		defer wg.Done()
		rc, hasTTY, lerr := eng.ContainerLogs(ctx, cid, true, "100")
		if lerr != nil {
			reqBroker.Publish("stderr", lerr.Error())
			return
		}
		defer rc.Close()
		_ = streammux.DemuxLogs(ctx, rc, hasTTY, s.Vault.Redactor(), func(ev rpc.LogEvent) {
			reqBroker.Publish(ev.Stream, ev.Line)
		})
	}()
	reqBroker.ServeSSE(w, r)
}

func (s *Server) handleContainerTerminalWS(w http.ResponseWriter, r *http.Request, claims *auth.Claims) {
	if claims != nil && claims.TokenScope == "read_only" {
		writeError(w, http.StatusForbidden, "token scope read_only denies interactive terminal sessions")
		return
	}
	ep, ok := s.authorizeResourceEndpoint(w, r, claims, r.URL.Query().Get("endpoint_id"), "operate")
	if !ok {
		return
	}
	cid := r.PathValue("id")
	eng, owned, err := s.Endpoints.OpenEngineForEndpoint(r.Context(), ep)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if owned {
		defer eng.Close()
	}
	shellBin := r.URL.Query().Get("shell")
	if shellBin != "/bin/bash" && shellBin != "/bin/ash" {
		shellBin = "/bin/sh"
	}
	execID, ptyConn, err := eng.ExecAttach(r.Context(), cid, []string{shellBin}, 120, 36)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	defer ptyConn.Close()
	_ = streammux.BridgeWebSocketPTY(r.Context(), w, r, ptyConn, func(cols, rows uint) error {
		return eng.ExecResize(r.Context(), execID, cols, rows)
	}, s.wsOriginPatterns(r)...)
}
