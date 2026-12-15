package auth

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/casbin/casbin/v2"
	"github.com/casbin/casbin/v2/model"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
)

const casbinModelConf = `
[request_definition]
r = sub, dom, obj, act

[policy_definition]
p = sub, dom, obj, act

[role_definition]
g = _, _, _

[policy_effect]
e = some(where (p.eft == allow))

[matchers]
m = g(r.sub, p.sub, r.dom) && (p.dom == r.dom || p.dom == "*") && keyMatch2(r.obj, p.obj) && (p.act == r.act || p.act == "*")
`

// RBAC enforces Casbin Domain-Scoped RBAC (org:project:env) and Object-Level Ownership (IDOR guard).
type RBAC struct {
	mu       sync.RWMutex
	enforcer *casbin.Enforcer
	store    *db.DB
}

// NewRBAC creates a Casbin domain-scoped RBAC enforcer backed by DB role_bindings.
func NewRBAC(store *db.DB) (*RBAC, error) {
	m, err := model.NewModelFromString(casbinModelConf)
	if err != nil {
		return nil, fmt.Errorf("parse casbin model: %w", err)
	}
	e, err := casbin.NewEnforcer(m)
	if err != nil {
		return nil, fmt.Errorf("create casbin enforcer: %w", err)
	}

	// Built-in role capabilities
	policies := [][]string{
		{"role:superadmin", "*", "*", "*"},
		{"role:org_admin", "*", "stack/*", "*"},
		{"role:org_admin", "*", "project/*", "*"},
		{"role:org_admin", "*", "env/*", "*"},
		{"role:org_admin", "*", "node/*", "*"},
		{"role:org_admin", "*", "secret/*", "*"},
		{"role:org_admin", "*", "bridge/*", "*"},
		{"role:org_admin", "*", "endpoint/*", "*"},
		{"role:org_admin", "*", "backup/*", "*"},
		{"role:org_admin", "*", "audit/*", "read"},
		{"role:developer", "*", "stack/*", "read"},
		{"role:developer", "*", "stack/*", "write"},
		{"role:developer", "*", "stack/*", "deploy"},
		{"role:developer", "*", "secret/*", "read"},
		{"role:developer", "*", "secret/*", "write"},
		{"role:developer", "*", "endpoint/*", "read"},
		{"role:developer", "*", "backup/*", "read"},
		{"role:viewer", "*", "stack/*", "read"},
		{"role:viewer", "*", "project/*", "read"},
		{"role:viewer", "*", "node/*", "read"},
		{"role:viewer", "*", "endpoint/*", "read"},
		{"role:viewer", "*", "audit/*", "read"},
	}
	for _, p := range policies {
		if _, err := e.AddPolicy(p[0], p[1], p[2], p[3]); err != nil {
			return nil, fmt.Errorf("seed casbin policy: %w", err)
		}
	}

	r := &RBAC{enforcer: e, store: store}
	if err := r.Reload(context.Background()); err != nil {
		return nil, err
	}
	return r, nil
}

// Domain builds a normalized org:project:env domain string.
func Domain(orgID, projectID, envID string) string {
	if orgID == "" {
		orgID = "*"
	}
	if projectID == "" {
		projectID = "*"
	}
	if envID == "" {
		envID = "*"
	}
	return fmt.Sprintf("%s:%s:%s", orgID, projectID, envID)
}

// Reload syncs role bindings from DB into the Casbin enforcer.
func (r *RBAC) Reload(ctx context.Context) error {
	bindings, err := r.store.ListRoleBindings(ctx, "")
	if err != nil {
		return fmt.Errorf("reload role bindings: %w", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.enforcer.ClearPolicy()

	// Re-add static role policies
	policies := [][]string{
		{"role:superadmin", "*", "*", "*"},
		{"role:org_admin", "*", "stack/*", "*"},
		{"role:org_admin", "*", "project/*", "*"},
		{"role:org_admin", "*", "env/*", "*"},
		{"role:org_admin", "*", "node/*", "*"},
		{"role:org_admin", "*", "secret/*", "*"},
		{"role:org_admin", "*", "bridge/*", "*"},
		{"role:org_admin", "*", "endpoint/*", "*"},
		{"role:org_admin", "*", "backup/*", "*"},
		{"role:org_admin", "*", "audit/*", "read"},
		{"role:developer", "*", "stack/*", "read"},
		{"role:developer", "*", "stack/*", "write"},
		{"role:developer", "*", "stack/*", "deploy"},
		{"role:developer", "*", "secret/*", "read"},
		{"role:developer", "*", "secret/*", "write"},
		{"role:developer", "*", "endpoint/*", "read"},
		{"role:developer", "*", "backup/*", "read"},
		{"role:viewer", "*", "stack/*", "read"},
		{"role:viewer", "*", "project/*", "read"},
		{"role:viewer", "*", "node/*", "read"},
		{"role:viewer", "*", "endpoint/*", "read"},
		{"role:viewer", "*", "audit/*", "read"},
	}
	for _, p := range policies {
		_, _ = r.enforcer.AddPolicy(p[0], p[1], p[2], p[3])
	}
	for _, b := range bindings {
		roleName := b.Role
		if !strings.HasPrefix(roleName, "role:") {
			roleName = "role:" + roleName
		}
		_, _ = r.enforcer.AddGroupingPolicy(b.UserID, roleName, Domain(b.OrgID, b.ProjectID, b.EnvID))
	}
	return nil
}

// Enforce checks domain-scoped authorization across exact domain, project-wildcard, and org-wildcard scopes.
func (r *RBAC) Enforce(claims *Claims, orgID, projectID, envID, object, action string) bool {
	if claims == nil {
		return false
	}
	if claims.IsSuperAdmin {
		return true
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	candidates := []string{
		Domain(orgID, projectID, envID),
		Domain(orgID, projectID, "*"),
		Domain(orgID, "*", "*"),
		"*:*:*",
	}
	for _, dom := range candidates {
		ok, err := r.enforcer.Enforce(claims.UserID, dom, object, action)
		if err == nil && ok {
			return true
		}
	}
	return false
}

// AuthorizeStack prevents CWE-639 IDOR by resolving the stack's true (org, project, env) from DB
// before checking RBAC permissions.
func (r *RBAC) AuthorizeStack(ctx context.Context, claims *Claims, stackID, action string) (bool, string, error) {
	st, err := r.store.GetStack(ctx, stackID)
	if err != nil {
		return false, "", err
	}
	orgID, projectID, err := r.store.GetEnvironmentScope(ctx, st.EnvID)
	if err != nil {
		return false, "", err
	}
	allowed := r.Enforce(claims, orgID, projectID, st.EnvID, "stack/"+stackID, action)
	return allowed, orgID, nil
}
