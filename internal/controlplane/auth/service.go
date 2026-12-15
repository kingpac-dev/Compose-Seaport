package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/config"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

const DefaultSessionTTL = 24 * time.Hour

// SetupStatus reports first-run readiness and OIDC status.
type SetupStatus struct {
	Initialized    bool   `json:"initialized"`
	KEKConfigured  bool   `json:"kek_configured"`
	DBDriver       string `json:"db_driver"`
	DefaultStacks  string `json:"default_stacks_dir"`
	PublicURL      string `json:"public_url,omitempty"`
	OIDCEnabled    bool   `json:"oidc_enabled"`
	OIDCProvider   string `json:"oidc_provider,omitempty"`
}

// SetupRequest carries initial admin & workspace bootstrap inputs.
type SetupRequest struct {
	Email        string `json:"email"`
	DisplayName  string `json:"display_name"`
	Password     string `json:"password"`
	OrgName      string `json:"org_name"`
	ProjectName  string `json:"project_name"`
	EnvName      string `json:"env_name"`
	NodeName     string `json:"node_name"`
}

// Service coordinates authentication, first-run wizard, OIDC, and RBAC.
type Service struct {
	store *db.DB
	cfg   *config.Config
	RBAC  *RBAC
	OIDC  *OIDCManager
}

func NewService(store *db.DB, cfg *config.Config) (*Service, error) {
	rbac, err := NewRBAC(store)
	if err != nil {
		return nil, err
	}
	svc := &Service{
		store: store,
		cfg:   cfg,
		RBAC:  rbac,
		OIDC:  NewOIDCManager(),
	}
	return svc, nil
}

// BootstrapAdminFromEnv initializes the first superadmin and default org/project/env/local-node
// if SEAPORT_ADMIN_EMAIL & SEAPORT_ADMIN_PASSWORD are set and no users exist yet.
func (s *Service) BootstrapAdminFromEnv(ctx context.Context) error {
	count, err := s.store.CountUsers(ctx)
	if err != nil {
		return err
	}
	if count > 0 {
		return s.EnsureLocalNode(ctx)
	}
	if s.cfg.AdminEmail == "" || s.cfg.AdminPassword == "" {
		return nil
	}
	_, err = s.CompleteSetupWizard(ctx, SetupRequest{
		Email:       s.cfg.AdminEmail,
		DisplayName: "Platform Admin",
		Password:    s.cfg.AdminPassword,
		OrgName:     "Default Organization",
		ProjectName: "Core Platform",
		EnvName:     "production",
		NodeName:    "local-primary",
	})
	return err
}

func (s *Service) SetupStatus(ctx context.Context) (*SetupStatus, error) {
	count, err := s.store.CountUsers(ctx)
	if err != nil {
		return nil, err
	}
	oidcStatus := s.OIDC.Status()
	return &SetupStatus{
		Initialized:   count > 0,
		KEKConfigured: s.cfg.KEKConfigured,
		DBDriver:      s.cfg.DBDriver,
		DefaultStacks: s.cfg.StacksDir,
		PublicURL:     s.cfg.PublicURL,
		OIDCEnabled:   oidcStatus.Enabled,
		OIDCProvider:  oidcStatus.ProviderName,
	}, nil
}

// CompleteSetupWizard creates the initial superadmin user, default Org -> Project -> Env, and local node.
func (s *Service) CompleteSetupWizard(ctx context.Context, req SetupRequest) (*db.User, error) {
	count, err := s.store.CountUsers(ctx)
	if err != nil {
		return nil, err
	}
	if count > 0 {
		return nil, fmt.Errorf("platform is already initialized")
	}
	if strings.TrimSpace(req.Email) == "" || !strings.Contains(req.Email, "@") {
		return nil, fmt.Errorf("valid admin email is required")
	}
	hash, err := HashPassword(req.Password)
	if err != nil {
		return nil, err
	}
	if req.DisplayName == "" {
		req.DisplayName = "Administrator"
	}
	if req.OrgName == "" {
		req.OrgName = "Default Organization"
	}
	if req.ProjectName == "" {
		req.ProjectName = "default"
	}
	if req.EnvName == "" {
		req.EnvName = "production"
	}
	if req.NodeName == "" {
		if hn, err := os.Hostname(); err == nil && hn != "" {
			req.NodeName = strings.ToLower(hn)
		} else {
			req.NodeName = "local-primary"
		}
	}

	user := &db.User{
		Email:        strings.ToLower(strings.TrimSpace(req.Email)),
		DisplayName:  req.DisplayName,
		PasswordHash: hash,
		IsSuperAdmin: true,
	}
	if err := s.store.CreateUser(ctx, user); err != nil {
		return nil, err
	}

	org := &types.Organization{Name: req.OrgName, Slug: "default"}
	if err := s.store.CreateOrganization(ctx, org); err != nil {
		return nil, err
	}
	proj := &types.Project{OrgID: org.ID, Name: req.ProjectName, Slug: "default"}
	if err := s.store.CreateProject(ctx, proj); err != nil {
		return nil, err
	}
	env := &types.Environment{ProjectID: proj.ID, Name: req.EnvName, Slug: "production"}
	if err := s.store.CreateEnvironment(ctx, env); err != nil {
		return nil, err
	}
	node := &types.Node{
		ID:         "local-node",
		OrgID:      org.ID,
		Name:       req.NodeName,
		Role:       "hybrid",
		Status:     "online",
		LastSeenAt: db.NowMillis(),
		Metadata: map[string]string{
			"mode":       "local",
			"stacks_dir": s.cfg.StacksDir,
		},
	}
	if err := s.store.UpsertNode(ctx, node); err != nil {
		return nil, err
	}
	_ = s.store.UpsertRoleBinding(ctx, &db.RoleBinding{
		UserID:    user.ID,
		OrgID:     org.ID,
		ProjectID: "*",
		EnvID:     "*",
		Role:      "superadmin",
	})
	_ = s.RBAC.Reload(ctx)
	return user, nil
}

// EnsureLocalNode guarantees the built-in local node exists once an org is present.
func (s *Service) EnsureLocalNode(ctx context.Context) error {
	orgs, err := s.store.ListOrganizations(ctx)
	if err != nil || len(orgs) == 0 {
		return err
	}
	if _, err := s.store.GetNode(ctx, "local-node"); err == nil {
		return nil
	}
	return s.store.UpsertNode(ctx, &types.Node{
		ID:         "local-node",
		OrgID:      orgs[0].ID,
		Name:       "local-primary",
		Role:       "hybrid",
		Status:     "online",
		LastSeenAt: db.NowMillis(),
		Metadata:   map[string]string{"mode": "local", "stacks_dir": s.cfg.StacksDir},
	})
}

// Login validates credentials and returns the user and signed JWT.
func (s *Service) Login(ctx context.Context, email, password string) (*db.User, string, error) {
	u, err := s.store.GetUserByEmail(ctx, strings.ToLower(strings.TrimSpace(email)))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, "", fmt.Errorf("invalid email or password")
		}
		return nil, "", err
	}
	if !VerifyPassword(password, u.PasswordHash) {
		return nil, "", fmt.Errorf("invalid email or password")
	}
	tok, err := s.IssueSessionForUser(u)
	return u, tok, err
}

func (s *Service) IssueSessionForUser(u *db.User) (string, error) {
	return IssueToken(s.cfg.JWTSecret, Claims{
		UserID:       u.ID,
		Email:        u.Email,
		DisplayName:  u.DisplayName,
		IsSuperAdmin: u.IsSuperAdmin,
	}, DefaultSessionTTL)
}

// AuthenticateRequest extracts and validates Bearer or cookie JWT.
func (s *Service) AuthenticateRequest(r *http.Request) (*Claims, error) {
	var token string
	if authHdr := r.Header.Get("Authorization"); strings.HasPrefix(authHdr, "Bearer ") {
		token = strings.TrimSpace(strings.TrimPrefix(authHdr, "Bearer "))
	} else if c, err := r.Cookie(SessionCookieName); err == nil {
		token = c.Value
	} else if q := r.URL.Query().Get("token"); q != "" {
		// Allowed for SSE / WebSocket browser connections that cannot set custom Authorization headers.
		token = q
	}
	if token == "" {
		return nil, fmt.Errorf("missing authentication token")
	}
	if strings.HasPrefix(token, patPrefix) {
		return s.AuthenticatePAT(r.Context(), token)
	}
	claims, err := ParseToken(s.cfg.JWTSecret, token)
	if err != nil {
		return nil, err
	}
	u, err := s.store.GetUserByID(r.Context(), claims.UserID)
	if err != nil || u == nil {
		return nil, fmt.Errorf("user account not found")
	}
	claims.IsSuperAdmin = u.IsSuperAdmin
	return claims, nil
}
