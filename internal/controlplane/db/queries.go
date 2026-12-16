package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

// User represents a platform user account.
type User struct {
	ID           string `json:"id"`
	Email        string `json:"email"`
	DisplayName  string `json:"display_name"`
	PasswordHash string `json:"-"`
	IsSuperAdmin bool   `json:"is_superadmin"`
	OIDCSubject  string `json:"oidc_subject,omitempty"`
	CreatedAt    int64  `json:"created_at"`
}

// RoleBinding links a user to an org/project/env scope with a Casbin role.
type RoleBinding struct {
	ID        string `json:"id"`
	UserID    string `json:"user_id"`
	OrgID     string `json:"org_id"`
	ProjectID string `json:"project_id"`
	EnvID     string `json:"env_id"`
	Role      string `json:"role"`
	CreatedAt int64  `json:"created_at"`
}

// NewID generates a UUIDv7 (time-ordered) string.
func NewID() string {
	id, err := uuid.NewV7()
	if err != nil {
		return uuid.NewString()
	}
	return id.String()
}

// NowMillis returns current Unix timestamp in milliseconds.
func NowMillis() int64 {
	return time.Now().UnixMilli()
}

func (d *DB) CountUsers(ctx context.Context) (int, error) {
	var count int
	if err := d.QueryRow(ctx, `SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
		return 0, fmt.Errorf("count users: %w", err)
	}
	return count, nil
}

func (d *DB) CreateUser(ctx context.Context, u *User) error {
	if u.ID == "" {
		u.ID = NewID()
	}
	if u.CreatedAt == 0 {
		u.CreatedAt = NowMillis()
	}
	sa := 0
	if u.IsSuperAdmin {
		sa = 1
	}
	_, err := d.Exec(ctx,
		`INSERT INTO users (id, email, display_name, password_hash, is_superadmin, oidc_subject, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		u.ID, u.Email, u.DisplayName, u.PasswordHash, sa, u.OIDCSubject, u.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert user: %w", err)
	}
	return nil
}

func (d *DB) GetUserByEmail(ctx context.Context, email string) (*User, error) {
	var u User
	var sa int
	var oidc sql.NullString
	err := d.QueryRow(ctx,
		`SELECT id, email, display_name, password_hash, is_superadmin, oidc_subject, created_at FROM users WHERE email = ?`,
		email,
	).Scan(&u.ID, &u.Email, &u.DisplayName, &u.PasswordHash, &sa, &oidc, &u.CreatedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, sql.ErrNoRows
		}
		return nil, fmt.Errorf("get user by email: %w", err)
	}
	u.IsSuperAdmin = sa == 1
	u.OIDCSubject = oidc.String
	return &u, nil
}

func (d *DB) GetUserByID(ctx context.Context, id string) (*User, error) {
	var u User
	var sa int
	var oidc sql.NullString
	err := d.QueryRow(ctx,
		`SELECT id, email, display_name, password_hash, is_superadmin, oidc_subject, created_at FROM users WHERE id = ?`,
		id,
	).Scan(&u.ID, &u.Email, &u.DisplayName, &u.PasswordHash, &sa, &oidc, &u.CreatedAt)
	if err != nil {
		return nil, err
	}
	u.IsSuperAdmin = sa == 1
	u.OIDCSubject = oidc.String
	return &u, nil
}

func (d *DB) ListUsers(ctx context.Context) ([]User, error) {
	rows, err := d.Query(ctx, `SELECT id, email, display_name, is_superadmin, oidc_subject, created_at FROM users ORDER BY created_at ASC`)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		var u User
		var sa int
		var oidc sql.NullString
		if err := rows.Scan(&u.ID, &u.Email, &u.DisplayName, &sa, &oidc, &u.CreatedAt); err != nil {
			return nil, err
		}
		u.IsSuperAdmin = sa == 1
		u.OIDCSubject = oidc.String
		out = append(out, u)
	}
	return out, rows.Err()
}

func (d *DB) UpsertRoleBinding(ctx context.Context, rb *RoleBinding) error {
	if rb.ID == "" {
		rb.ID = NewID()
	}
	if rb.CreatedAt == 0 {
		rb.CreatedAt = NowMillis()
	}
	_, err := d.Exec(ctx,
		`INSERT INTO role_bindings (id, user_id, org_id, project_id, env_id, role, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(user_id, org_id, project_id, env_id) DO UPDATE SET role = excluded.role`,
		rb.ID, rb.UserID, rb.OrgID, rb.ProjectID, rb.EnvID, rb.Role, rb.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("upsert role binding: %w", err)
	}
	return nil
}

func (d *DB) ListRoleBindings(ctx context.Context, userID string) ([]RoleBinding, error) {
	q := `SELECT id, user_id, org_id, project_id, env_id, role, created_at FROM role_bindings`
	var args []any
	if userID != "" {
		q += ` WHERE user_id = ?`
		args = append(args, userID)
	}
	rows, err := d.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list role bindings: %w", err)
	}
	defer rows.Close()
	out := []RoleBinding{}
	for rows.Next() {
		var rb RoleBinding
		if err := rows.Scan(&rb.ID, &rb.UserID, &rb.OrgID, &rb.ProjectID, &rb.EnvID, &rb.Role, &rb.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, rb)
	}
	return out, rows.Err()
}

func (d *DB) CreateOrganization(ctx context.Context, o *types.Organization) error {
	if o.ID == "" {
		o.ID = NewID()
	}
	if o.CreatedAt == 0 {
		o.CreatedAt = NowMillis()
	}
	_, err := d.Exec(ctx, `INSERT INTO organizations (id, name, slug, created_at) VALUES (?, ?, ?, ?)`, o.ID, o.Name, o.Slug, o.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert organization: %w", err)
	}
	return nil
}

func (d *DB) ListOrganizations(ctx context.Context) ([]types.Organization, error) {
	rows, err := d.Query(ctx, `SELECT id, name, slug, created_at FROM organizations ORDER BY created_at ASC`)
	if err != nil {
		return nil, fmt.Errorf("list organizations: %w", err)
	}
	defer rows.Close()
	out := []types.Organization{}
	for rows.Next() {
		var o types.Organization
		if err := rows.Scan(&o.ID, &o.Name, &o.Slug, &o.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

func (d *DB) CreateProject(ctx context.Context, p *types.Project) error {
	if p.ID == "" {
		p.ID = NewID()
	}
	if p.CreatedAt == 0 {
		p.CreatedAt = NowMillis()
	}
	_, err := d.Exec(ctx, `INSERT INTO projects (id, org_id, name, slug, created_at) VALUES (?, ?, ?, ?, ?)`, p.ID, p.OrgID, p.Name, p.Slug, p.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert project: %w", err)
	}
	return nil
}

func (d *DB) ListProjects(ctx context.Context, orgID string) ([]types.Project, error) {
	q := `SELECT id, org_id, name, slug, created_at FROM projects`
	var args []any
	if orgID != "" {
		q += ` WHERE org_id = ?`
		args = append(args, orgID)
	}
	q += ` ORDER BY created_at ASC`
	rows, err := d.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list projects: %w", err)
	}
	defer rows.Close()
	out := []types.Project{}
	for rows.Next() {
		var p types.Project
		if err := rows.Scan(&p.ID, &p.OrgID, &p.Name, &p.Slug, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (d *DB) GetProject(ctx context.Context, id string) (*types.Project, error) {
	var p types.Project
	err := d.QueryRow(ctx, `SELECT id, org_id, name, slug, created_at FROM projects WHERE id = ?`, id).Scan(&p.ID, &p.OrgID, &p.Name, &p.Slug, &p.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (d *DB) CreateEnvironment(ctx context.Context, e *types.Environment) error {
	if e.ID == "" {
		e.ID = NewID()
	}
	if e.CreatedAt == 0 {
		e.CreatedAt = NowMillis()
	}
	_, err := d.Exec(ctx, `INSERT INTO environments (id, project_id, name, slug, created_at) VALUES (?, ?, ?, ?, ?)`, e.ID, e.ProjectID, e.Name, e.Slug, e.CreatedAt)
	if err != nil {
		return fmt.Errorf("insert environment: %w", err)
	}
	return nil
}

func (d *DB) ListEnvironments(ctx context.Context, projectID string) ([]types.Environment, error) {
	q := `SELECT id, project_id, name, slug, created_at FROM environments`
	var args []any
	if projectID != "" {
		q += ` WHERE project_id = ?`
		args = append(args, projectID)
	}
	q += ` ORDER BY created_at ASC`
	rows, err := d.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list environments: %w", err)
	}
	defer rows.Close()
	out := []types.Environment{}
	for rows.Next() {
		var e types.Environment
		if err := rows.Scan(&e.ID, &e.ProjectID, &e.Name, &e.Slug, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (d *DB) GetEnvironmentScope(ctx context.Context, envID string) (orgID, projectID string, err error) {
	err = d.QueryRow(ctx,
		`SELECT p.org_id, e.project_id FROM environments e JOIN projects p ON e.project_id = p.id WHERE e.id = ?`,
		envID,
	).Scan(&orgID, &projectID)
	return
}

func (d *DB) UpsertNode(ctx context.Context, n *types.Node) error {
	if n.ID == "" {
		n.ID = NewID()
	}
	metaBytes, _ := json.Marshal(n.Metadata)
	if len(metaBytes) == 0 {
		metaBytes = []byte("{}")
	}
	var fp any
	if n.CertFingerprint != "" {
		fp = n.CertFingerprint
	}
	_, err := d.Exec(ctx,
		`INSERT INTO nodes (id, org_id, name, role, status, cert_fingerprint, metadata_json, last_seen_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET name = excluded.name, role = excluded.role, status = excluded.status,
		 cert_fingerprint = COALESCE(excluded.cert_fingerprint, nodes.cert_fingerprint),
		 metadata_json = excluded.metadata_json, last_seen_at = excluded.last_seen_at`,
		n.ID, n.OrgID, n.Name, n.Role, n.Status, fp, string(metaBytes), n.LastSeenAt,
	)
	if err != nil {
		return fmt.Errorf("upsert node: %w", err)
	}
	return nil
}

func (d *DB) ListNodes(ctx context.Context, orgID string) ([]types.Node, error) {
	q := `SELECT n.id, n.org_id, n.name, n.role,
	      CASE WHEN nm.node_id IS NOT NULL THEN 'maintenance' ELSE n.status END,
	      n.cert_fingerprint, n.metadata_json, n.last_seen_at
	      FROM nodes n
	      LEFT JOIN node_maintenance nm ON nm.node_id = n.id`
	var args []any
	if orgID != "" {
		q += ` WHERE n.org_id = ?`
		args = append(args, orgID)
	}
	rows, err := d.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list nodes: %w", err)
	}
	defer rows.Close()
	out := []types.Node{}
	for rows.Next() {
		var n types.Node
		var fp, metaJSON sql.NullString
		var lastSeen sql.NullInt64
		if err := rows.Scan(&n.ID, &n.OrgID, &n.Name, &n.Role, &n.Status, &fp, &metaJSON, &lastSeen); err != nil {
			return nil, err
		}
		n.CertFingerprint = fp.String
		n.LastSeenAt = lastSeen.Int64
		if metaJSON.String != "" {
			_ = json.Unmarshal([]byte(metaJSON.String), &n.Metadata)
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (d *DB) GetNode(ctx context.Context, id string) (*types.Node, error) {
	var n types.Node
	var fp, metaJSON sql.NullString
	var lastSeen sql.NullInt64
	err := d.QueryRow(ctx,
		`SELECT n.id, n.org_id, n.name, n.role,
		 CASE WHEN nm.node_id IS NOT NULL THEN 'maintenance' ELSE n.status END,
		 n.cert_fingerprint, n.metadata_json, n.last_seen_at
		 FROM nodes n
		 LEFT JOIN node_maintenance nm ON nm.node_id = n.id
		 WHERE n.id = ?`, id,
	).Scan(&n.ID, &n.OrgID, &n.Name, &n.Role, &n.Status, &fp, &metaJSON, &lastSeen)
	if err != nil {
		return nil, err
	}
	n.CertFingerprint = fp.String
	n.LastSeenAt = lastSeen.Int64
	if metaJSON.String != "" {
		_ = json.Unmarshal([]byte(metaJSON.String), &n.Metadata)
	}
	return &n, nil
}

func (d *DB) UpsertStack(ctx context.Context, s *types.Stack) error {
	now := NowMillis()
	if s.ID == "" {
		s.ID = NewID()
	}
	if s.CreatedAt == 0 {
		s.CreatedAt = now
	}
	s.UpdatedAt = now
	wp, _ := json.Marshal(s.WatchPaths)
	if len(wp) == 0 || string(wp) == "null" {
		wp = []byte("[]")
	}
	adopted := 0
	if s.AdoptedFromCLI {
		adopted = 1
	}
	if s.ProxyDriver == "" {
		s.ProxyDriver = "caddy"
	}
	if s.RolloutStrategy == "" {
		s.RolloutStrategy = "zero_downtime"
	}
	_, err := d.Exec(ctx,
		`INSERT INTO stacks (id, env_id, node_id, name, project_slug, disk_path, git_repo_url, git_branch, watch_paths_json, proxy_driver, rollout_strategy, status, adopted_from_cli, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(node_id, name) DO UPDATE SET
		 env_id = excluded.env_id, project_slug = excluded.project_slug, disk_path = excluded.disk_path,
		 git_repo_url = excluded.git_repo_url, git_branch = excluded.git_branch, watch_paths_json = excluded.watch_paths_json,
		 proxy_driver = excluded.proxy_driver, rollout_strategy = excluded.rollout_strategy, status = excluded.status,
		 adopted_from_cli = excluded.adopted_from_cli, updated_at = excluded.updated_at`,
		s.ID, s.EnvID, s.NodeID, s.Name, s.ProjectSlug, s.DiskPath, s.GitRepoURL, s.GitBranch, string(wp),
		s.ProxyDriver, s.RolloutStrategy, s.Status, adopted, s.CreatedAt, s.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("upsert stack: %w", err)
	}
	var persistedID string
	if qerr := d.QueryRow(ctx, `SELECT id FROM stacks WHERE node_id = ? AND name = ?`, s.NodeID, s.Name).Scan(&persistedID); qerr == nil && persistedID != "" {
		s.ID = persistedID
	}
	return nil
}

func (d *DB) ListStacks(ctx context.Context, envID string) ([]types.Stack, error) {
	q := `SELECT id, env_id, node_id, name, project_slug, disk_path, git_repo_url, git_branch, watch_paths_json, proxy_driver, rollout_strategy, status, adopted_from_cli, created_at, updated_at FROM stacks`
	var args []any
	if envID != "" {
		q += ` WHERE env_id = ?`
		args = append(args, envID)
	}
	q += ` ORDER BY updated_at DESC`
	rows, err := d.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list stacks: %w", err)
	}
	defer rows.Close()
	out := []types.Stack{}
	for rows.Next() {
		s, err := scanStack(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (d *DB) GetStack(ctx context.Context, id string) (*types.Stack, error) {
	row := d.QueryRow(ctx,
		`SELECT id, env_id, node_id, name, project_slug, disk_path, git_repo_url, git_branch, watch_paths_json, proxy_driver, rollout_strategy, status, adopted_from_cli, created_at, updated_at FROM stacks WHERE id = ?`,
		id,
	)
	s, err := scanStack(row)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// IsStackAdminOnly reports whether a stack is restricted to administrators (access_mode = administrators).
func (d *DB) IsStackAdminOnly(ctx context.Context, stackID string) (bool, error) {
	var mode string
	err := d.QueryRow(ctx, `SELECT access_mode FROM git_stack_configs WHERE stack_id = ?`, stackID).Scan(&mode)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("load stack access mode: %w", err)
	}
	return mode == "administrators", nil
}

func (d *DB) DeleteStackRecord(ctx context.Context, id string) error {
	_, err := d.Exec(ctx, `DELETE FROM stacks WHERE id = ?`, id)
	return err
}

func scanStack(s interface{ Scan(dest ...any) error }) (types.Stack, error) {
	var st types.Stack
	var wpJSON string
	var adopted int
	err := s.Scan(
		&st.ID, &st.EnvID, &st.NodeID, &st.Name, &st.ProjectSlug, &st.DiskPath,
		&st.GitRepoURL, &st.GitBranch, &wpJSON, &st.ProxyDriver, &st.RolloutStrategy,
		&st.Status, &adopted, &st.CreatedAt, &st.UpdatedAt,
	)
	if err != nil {
		return st, err
	}
	st.AdoptedFromCLI = adopted == 1
	if wpJSON != "" {
		_ = json.Unmarshal([]byte(wpJSON), &st.WatchPaths)
	}
	return st, nil
}

func (d *DB) GetSetting(ctx context.Context, key string) (string, error) {
	var val string
	err := d.QueryRow(ctx, `SELECT value FROM settings WHERE key = ?`, key).Scan(&val)
	if err != nil {
		return "", err
	}
	return val, nil
}

func (d *DB) SetSetting(ctx context.Context, key, val string) error {
	_, err := d.Exec(ctx,
		`INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		key, val, NowMillis(),
	)
	return err
}
