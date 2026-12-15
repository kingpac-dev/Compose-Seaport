package endpoints

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	agentclient "github.com/kingpac-dev/compose-seaport/internal/agent/client"
	"github.com/kingpac-dev/compose-seaport/internal/agent/engine"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/auth"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/bridge"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/config"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/tunnel"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/vault"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

// WizardCommands contains copy-ready installation commands for Linux/WSL and Windows WCS.
type WizardCommands struct {
	LinuxWSL  string `json:"linux_wsl"`
	WindowsWCS string `json:"windows_wcs"`
	JoinToken string `json:"join_token,omitempty"`
}

// CreateEndpointRequest defines input for creating an infrastructure environment in /endpoints or the Quick Setup Wizard.
type CreateEndpointRequest struct {
	OrgID                    string   `json:"org_id"`
	Name                     string   `json:"name"`
	EnvType                  string   `json:"env_type"`     // docker_standalone, docker_swarm, podman, kubernetes, aci
	ConnectMode              string   `json:"connect_mode"` // seaport_agent, portainer_agent, docker_api, socket, edge_agent, kubernetes_api
	URL                      string   `json:"url"`
	PublicURL                string   `json:"public_url"`
	GroupID                  string   `json:"group_id"`
	GroupName                string   `json:"group_name"`
	Tags                     []string `json:"tags"`
	TLSEnabled               bool     `json:"tls_enabled"`
	TLSSkipVerify            bool     `json:"tls_skip_verify"`
	TLSCACertPEM             string   `json:"tls_ca_pem"`
	TLSCertPEM               string   `json:"tls_cert_pem"`
	TLSKeyPEM                string   `json:"tls_key_pem"`
	NodeID                   string   `json:"node_id"`
	RegisterOnPortainerConnID string  `json:"register_on_portainer_conn_id"`
}

// CreateEndpointResponse returns the created endpoint along with copy-ready onboarding commands.
type CreateEndpointResponse struct {
	Endpoint *types.Endpoint `json:"endpoint"`
	Commands WizardCommands  `json:"commands"`
}

// UpdateEndpointRequest updates endpoint metadata, group, tags, TLS config, and optionally syncs back to Portainer.io.
type UpdateEndpointRequest struct {
	Name            string   `json:"name"`
	EnvType         string   `json:"env_type"`
	ConnectMode     string   `json:"connect_mode"`
	URL             string   `json:"url"`
	PublicURL       string   `json:"public_url"`
	GroupID         string   `json:"group_id"`
	GroupName       string   `json:"group_name"`
	Tags            []string `json:"tags"`
	TLSEnabled      *bool    `json:"tls_enabled"`
	TLSSkipVerify   *bool    `json:"tls_skip_verify"`
	TLSCACertPEM    string   `json:"tls_ca_pem"`
	TLSCertPEM      string   `json:"tls_cert_pem"`
	TLSKeyPEM       string   `json:"tls_key_pem"`
	SyncToPortainer *bool    `json:"sync_to_portainer"`
}

// AccessEntryInput defines a user-role policy row saved from the Manage Access modal.
type AccessEntryInput struct {
	UserID string `json:"user_id"`
	Role   string `json:"role"` // endpoint_admin, operator, helpdesk, read_only
}

// ListFilter filters and sorts /api/v1/endpoints results.
type ListFilter struct {
	OrgID   string
	Search  string
	GroupID string
	EnvType string
	Source  string // "", "native", "portainer"
	Tag     string
	SortBy  string // name, type, url, group_name, status
	SortDir string // asc, desc
}

// SyncSummary summarizes an idempotent Portainer.io -> Compose Seaport Environment sync run.
type SyncSummary struct {
	ConnectionsScanned int      `json:"connections_scanned"`
	GroupsSynced       int      `json:"groups_synced"`
	TagsSynced         int      `json:"tags_synced"`
	EndpointsSynced    int      `json:"endpoints_synced"`
	Errors             []string `json:"errors,omitempty"`
}

type tlsBundle struct {
	CAPEM   string `json:"ca_pem,omitempty"`
	CertPEM string `json:"cert_pem,omitempty"`
	KeyPEM  string `json:"key_pem,omitempty"`
}

// Service manages infrastructure Environments (/endpoints), Groups, Tags, per-endpoint Access Control,
// live Docker/Kubernetes proxy routing, and two-way Portainer.io synchronization.
type Service struct {
	store      *db.DB
	vault      *vault.Vault
	hub        *tunnel.Hub
	bridge     *bridge.Service
	localAgent *agentclient.LocalAgent
	cfg        *config.Config
}

func NewService(
	store *db.DB,
	v *vault.Vault,
	hub *tunnel.Hub,
	bridgeSvc *bridge.Service,
	localAgent *agentclient.LocalAgent,
	cfg *config.Config,
) *Service {
	return &Service{
		store:      store,
		vault:      v,
		hub:        hub,
		bridge:     bridgeSvc,
		localAgent: localAgent,
		cfg:        cfg,
	}
}

// EnsureDefaults idempotently seeds default groups (Unassigned, Production, UAT, DevOps) and the local socket endpoint.
func (s *Service) EnsureDefaults(ctx context.Context, orgID string) error {
	if orgID == "" {
		return nil
	}
	var gCount int
	if err := s.store.QueryRow(ctx, `SELECT COUNT(*) FROM endpoint_groups WHERE org_id = ?`, orgID).Scan(&gCount); err == nil && gCount == 0 {
		defaults := []struct {
			name string
			desc string
		}{
			{"Unassigned", "Default group for newly added environments"},
			{"Production", "Production workloads and clusters"},
			{"UAT", "User Acceptance Testing environments"},
			{"DevOps", "CI/CD, tooling, and platform operations clusters"},
		}
		now := db.NowMillis()
		for _, dg := range defaults {
			_, _ = s.store.Exec(ctx,
				`INSERT INTO endpoint_groups (id, org_id, name, description, tags_json, portainer_conn_id, portainer_group_id, created_at)
				 VALUES (?, ?, ?, ?, '[]', '', 0, ?)
				 ON CONFLICT(org_id, name) DO NOTHING`,
				db.NewID(), orgID, dg.name, dg.desc, now,
			)
		}
	}

	var epCount int
	if err := s.store.QueryRow(ctx, `SELECT COUNT(*) FROM endpoints WHERE org_id = ?`, orgID).Scan(&epCount); err == nil && epCount == 0 {
		prodGroupID := s.findGroupIDByName(ctx, orgID, "Production")
		now := db.NowMillis()
		status := "offline"
		var snap types.EndpointSnapshot
		if s.localAgent != nil && s.localAgent.Engine != nil {
			if ver, err := s.localAgent.Engine.Ping(ctx); err == nil {
				status = "online"
				snap.Version = ver
			}
		}
		snapJSON, _ := json.Marshal(snap)
		_, _ = s.store.Exec(ctx,
			`INSERT INTO endpoints (id, org_id, name, env_type, connect_mode, url, public_url, group_id, group_name, tags_json, status, tls_enabled, tls_skip_verify, tls_secret_id, node_id, portainer_conn_id, portainer_endpoint_id, snapshot_json, last_check_at, created_at, updated_at)
			 VALUES (?, ?, 'local', 'docker_standalone', 'socket', 'unix:///var/run/docker.sock', '', ?, 'Production', '[]', ?, 0, 0, '', 'local-node', '', 0, ?, ?, ?, ?)`,
			db.NewID(), orgID, prodGroupID, status, string(snapJSON), now, now, now,
		)
	}
	return nil
}

func (s *Service) findGroupIDByName(ctx context.Context, orgID, name string) string {
	var id string
	_ = s.store.QueryRow(ctx, `SELECT id FROM endpoint_groups WHERE org_id = ? AND LOWER(name) = LOWER(?) LIMIT 1`, orgID, name).Scan(&id)
	return id
}

func (s *Service) resolveGroup(ctx context.Context, orgID, groupID, groupName string) (string, string) {
	if groupID != "" {
		var name string
		if err := s.store.QueryRow(ctx, `SELECT name FROM endpoint_groups WHERE id = ? AND org_id = ?`, groupID, orgID).Scan(&name); err == nil {
			return groupID, name
		}
	}
	if strings.TrimSpace(groupName) != "" {
		var id, exactName string
		if err := s.store.QueryRow(ctx, `SELECT id, name FROM endpoint_groups WHERE org_id = ? AND LOWER(name) = LOWER(?) LIMIT 1`, orgID, strings.TrimSpace(groupName)).Scan(&id, &exactName); err == nil {
			return id, exactName
		}
	}
	unassignedID := s.findGroupIDByName(ctx, orgID, "Unassigned")
	return unassignedID, "Unassigned"
}

// --- Groups & Tags ---

func (s *Service) ListGroups(ctx context.Context, orgID string) ([]types.EndpointGroup, error) {
	if err := s.EnsureDefaults(ctx, orgID); err != nil {
		return nil, err
	}
	rows, err := s.store.Query(ctx,
		`SELECT g.id, g.org_id, g.name, g.description, g.tags_json, g.portainer_conn_id, g.portainer_group_id, g.created_at,
		        (SELECT COUNT(*) FROM endpoints e WHERE e.org_id = g.org_id AND (e.group_id = g.id OR LOWER(e.group_name) = LOWER(g.name)))
		 FROM endpoint_groups g WHERE g.org_id = ? ORDER BY g.name ASC`, orgID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []types.EndpointGroup{}
	for rows.Next() {
		var g types.EndpointGroup
		var tagsJSON string
		if err := rows.Scan(&g.ID, &g.OrgID, &g.Name, &g.Description, &tagsJSON, &g.PortainerConnID, &g.PortainerGroupID, &g.CreatedAt, &g.EndpointCount); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(tagsJSON), &g.Tags)
		if g.Tags == nil {
			g.Tags = []string{}
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Service) CreateGroup(ctx context.Context, orgID, name, description string, tags []string) (*types.EndpointGroup, error) {
	name = strings.TrimSpace(name)
	if orgID == "" || name == "" {
		return nil, fmt.Errorf("org_id and name are required")
	}
	if err := s.EnsureDefaults(ctx, orgID); err != nil {
		return nil, err
	}
	if tags == nil {
		tags = []string{}
	}
	tj, _ := json.Marshal(tags)
	id := db.NewID()
	now := db.NowMillis()
	_, err := s.store.Exec(ctx,
		`INSERT INTO endpoint_groups (id, org_id, name, description, tags_json, portainer_conn_id, portainer_group_id, created_at)
		 VALUES (?, ?, ?, ?, ?, '', 0, ?)`,
		id, orgID, name, strings.TrimSpace(description), string(tj), now,
	)
	if err != nil {
		return nil, fmt.Errorf("create group: %w", err)
	}
	return &types.EndpointGroup{
		ID: id, OrgID: orgID, Name: name, Description: strings.TrimSpace(description), Tags: tags, CreatedAt: now,
	}, nil
}

func (s *Service) UpdateGroup(ctx context.Context, orgID, id, name, description string, tags []string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("name is required")
	}
	if tags == nil {
		tags = []string{}
	}
	tj, _ := json.Marshal(tags)
	res, err := s.store.Exec(ctx,
		`UPDATE endpoint_groups SET name = ?, description = ?, tags_json = ? WHERE id = ? AND org_id = ?`,
		name, strings.TrimSpace(description), string(tj), id, orgID,
	)
	if err != nil {
		return err
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		return sql.ErrNoRows
	}
	_, _ = s.store.Exec(ctx, `UPDATE endpoints SET group_name = ? WHERE group_id = ? AND org_id = ?`, name, id, orgID)
	return nil
}

func (s *Service) DeleteGroup(ctx context.Context, orgID, id string) error {
	var name string
	if err := s.store.QueryRow(ctx, `SELECT name FROM endpoint_groups WHERE id = ? AND org_id = ?`, id, orgID).Scan(&name); err != nil {
		return err
	}
	if strings.EqualFold(name, "Unassigned") {
		return fmt.Errorf("cannot delete built-in Unassigned group")
	}
	unassignedID := s.findGroupIDByName(ctx, orgID, "Unassigned")
	_, _ = s.store.Exec(ctx, `UPDATE endpoints SET group_id = ?, group_name = 'Unassigned' WHERE org_id = ? AND (group_id = ? OR LOWER(group_name) = LOWER(?))`, unassignedID, orgID, id, name)
	_, err := s.store.Exec(ctx, `DELETE FROM endpoint_groups WHERE id = ? AND org_id = ?`, id, orgID)
	return err
}

func (s *Service) ListTags(ctx context.Context, orgID string) ([]types.EndpointTag, error) {
	if err := s.EnsureDefaults(ctx, orgID); err != nil {
		return nil, err
	}
	rows, err := s.store.Query(ctx,
		`SELECT id, org_id, name, portainer_conn_id, portainer_tag_id, created_at FROM endpoint_tags WHERE org_id = ? ORDER BY name ASC`, orgID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	eps, _ := s.ListEndpoints(ctx, ListFilter{OrgID: orgID})
	tagCounts := map[string]int{}
	for _, ep := range eps {
		for _, tg := range ep.Tags {
			tagCounts[strings.ToLower(tg)]++
		}
	}
	out := []types.EndpointTag{}
	for rows.Next() {
		var t types.EndpointTag
		if err := rows.Scan(&t.ID, &t.OrgID, &t.Name, &t.PortainerConnID, &t.PortainerTagID, &t.CreatedAt); err != nil {
			return nil, err
		}
		t.EndpointCount = tagCounts[strings.ToLower(t.Name)]
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Service) CreateTag(ctx context.Context, orgID, name string) (*types.EndpointTag, error) {
	name = strings.TrimSpace(name)
	if orgID == "" || name == "" {
		return nil, fmt.Errorf("org_id and name are required")
	}
	id := db.NewID()
	now := db.NowMillis()
	_, err := s.store.Exec(ctx,
		`INSERT INTO endpoint_tags (id, org_id, name, portainer_conn_id, portainer_tag_id, created_at)
		 VALUES (?, ?, ?, '', 0, ?)`,
		id, orgID, name, now,
	)
	if err != nil {
		return nil, err
	}
	return &types.EndpointTag{ID: id, OrgID: orgID, Name: name, CreatedAt: now}, nil
}

func (s *Service) DeleteTag(ctx context.Context, orgID, id string) error {
	var tagName string
	if err := s.store.QueryRow(ctx, `SELECT name FROM endpoint_tags WHERE id = ? AND org_id = ?`, id, orgID).Scan(&tagName); err != nil {
		return err
	}
	if _, err := s.store.Exec(ctx, `DELETE FROM endpoint_tags WHERE id = ? AND org_id = ?`, id, orgID); err != nil {
		return err
	}
	// Strip tag from endpoints referencing it
	eps, _ := s.ListEndpoints(ctx, ListFilter{OrgID: orgID, Tag: tagName})
	for _, ep := range eps {
		filtered := make([]string, 0, len(ep.Tags))
		for _, t := range ep.Tags {
			if !strings.EqualFold(t, tagName) {
				filtered = append(filtered, t)
			}
		}
		tj, _ := json.Marshal(filtered)
		_, _ = s.store.Exec(ctx, `UPDATE endpoints SET tags_json = ? WHERE id = ?`, string(tj), ep.ID)
	}
	return nil
}

// --- Endpoints CRUD & Wizard ---

func (s *Service) ListEndpoints(ctx context.Context, f ListFilter) ([]types.Endpoint, error) {
	if f.OrgID != "" {
		if err := s.EnsureDefaults(ctx, f.OrgID); err != nil {
			return nil, err
		}
	}
	q := `SELECT e.id, e.org_id, e.name, e.env_type, e.connect_mode, e.url, e.public_url, e.group_id, e.group_name,
	             e.tags_json, e.status, e.tls_enabled, e.tls_skip_verify, e.tls_secret_id, e.node_id,
	             e.portainer_conn_id, COALESCE(pc.name, ''), e.portainer_endpoint_id, e.snapshot_json,
	             e.last_check_at, e.created_at, e.updated_at,
	             (SELECT COUNT(*) FROM endpoint_access ea WHERE ea.endpoint_id = e.id)
	      FROM endpoints e
	      LEFT JOIN portainer_connections pc ON pc.id = e.portainer_conn_id
	      WHERE 1=1`
	var args []any
	if f.OrgID != "" {
		q += ` AND e.org_id = ?`
		args = append(args, f.OrgID)
	}
	rows, err := s.store.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list endpoints: %w", err)
	}
	defer rows.Close()

	var all []types.Endpoint
	for rows.Next() {
		ep, err := scanEndpointRow(rows)
		if err != nil {
			return nil, err
		}
		if f.Search != "" {
			needle := strings.ToLower(strings.TrimSpace(f.Search))
			if !strings.Contains(strings.ToLower(ep.Name), needle) &&
				!strings.Contains(strings.ToLower(ep.URL), needle) &&
				!strings.Contains(strings.ToLower(ep.GroupName), needle) &&
				!strings.Contains(strings.ToLower(ep.EnvType), needle) {
				continue
			}
		}
		if f.GroupID != "" && ep.GroupID != f.GroupID && !strings.EqualFold(ep.GroupName, f.GroupID) {
			continue
		}
		if f.EnvType != "" && ep.EnvType != f.EnvType {
			continue
		}
		if f.Source == "native" && ep.PortainerConnID != "" {
			continue
		}
		if f.Source == "portainer" && ep.PortainerConnID == "" {
			continue
		}
		if f.Tag != "" {
			matched := false
			for _, t := range ep.Tags {
				if strings.EqualFold(t, f.Tag) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		// Refresh live tunnel status if backed by an outbound seaport-agent
		if s.hub != nil && ep.NodeID != "" && ep.NodeID != "local-node" {
			if s.hub.IsConnected(ep.NodeID) {
				ep.Status = "online"
			}
		}
		all = append(all, ep)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if all == nil {
		all = []types.Endpoint{}
	}

	sortEndpoints(all, f.SortBy, f.SortDir)
	return all, nil
}

func sortEndpoints(items []types.Endpoint, sortBy, sortDir string) {
	desc := strings.EqualFold(sortDir, "desc")
	sort.SliceStable(items, func(i, j int) bool {
		var cmp int
		switch strings.ToLower(sortBy) {
		case "type", "env_type":
			cmp = strings.Compare(strings.ToLower(items[i].EnvType), strings.ToLower(items[j].EnvType))
		case "url":
			cmp = strings.Compare(strings.ToLower(items[i].URL), strings.ToLower(items[j].URL))
		case "group", "group_name":
			cmp = strings.Compare(strings.ToLower(items[i].GroupName), strings.ToLower(items[j].GroupName))
		case "status":
			cmp = strings.Compare(strings.ToLower(items[i].Status), strings.ToLower(items[j].Status))
		default:
			cmp = strings.Compare(strings.ToLower(items[i].Name), strings.ToLower(items[j].Name))
		}
		if cmp == 0 {
			cmp = strings.Compare(strings.ToLower(items[i].Name), strings.ToLower(items[j].Name))
		}
		if desc {
			return cmp > 0
		}
		return cmp < 0
	})
}

func (s *Service) GetEndpoint(ctx context.Context, id string) (*types.Endpoint, error) {
	row := s.store.QueryRow(ctx,
		`SELECT e.id, e.org_id, e.name, e.env_type, e.connect_mode, e.url, e.public_url, e.group_id, e.group_name,
		        e.tags_json, e.status, e.tls_enabled, e.tls_skip_verify, e.tls_secret_id, e.node_id,
		        e.portainer_conn_id, COALESCE(pc.name, ''), e.portainer_endpoint_id, e.snapshot_json,
		        e.last_check_at, e.created_at, e.updated_at,
		        (SELECT COUNT(*) FROM endpoint_access ea WHERE ea.endpoint_id = e.id)
		 FROM endpoints e
		 LEFT JOIN portainer_connections pc ON pc.id = e.portainer_conn_id
		 WHERE e.id = ?`, id,
	)
	ep, err := scanEndpointRow(row)
	if err != nil {
		return nil, err
	}
	if s.hub != nil && ep.NodeID != "" && ep.NodeID != "local-node" && s.hub.IsConnected(ep.NodeID) {
		ep.Status = "online"
	}
	return &ep, nil
}

func scanEndpointRow(s interface{ Scan(dest ...any) error }) (types.Endpoint, error) {
	var ep types.Endpoint
	var tagsJSON, snapJSON string
	var tlsEnabled, tlsSkip, accessCount int
	err := s.Scan(
		&ep.ID, &ep.OrgID, &ep.Name, &ep.EnvType, &ep.ConnectMode, &ep.URL, &ep.PublicURL,
		&ep.GroupID, &ep.GroupName, &tagsJSON, &ep.Status, &tlsEnabled, &tlsSkip, &ep.TLSSecretID,
		&ep.NodeID, &ep.PortainerConnID, &ep.PortainerConnName, &ep.PortainerEndpointID,
		&snapJSON, &ep.LastCheckAt, &ep.CreatedAt, &ep.UpdatedAt, &accessCount,
	)
	if err != nil {
		return ep, err
	}
	ep.TLSEnabled = tlsEnabled == 1
	ep.TLSSkipVerify = tlsSkip == 1
	ep.Restricted = accessCount > 0
	_ = json.Unmarshal([]byte(tagsJSON), &ep.Tags)
	if ep.Tags == nil {
		ep.Tags = []string{}
	}
	if snapJSON != "" && snapJSON != "{}" {
		_ = json.Unmarshal([]byte(snapJSON), &ep.Snapshot)
	}
	return ep, nil
}

func normalizeEnvType(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "docker_standalone", "docker", "":
		return "docker_standalone"
	case "docker_swarm", "swarm":
		return "docker_swarm"
	case "podman":
		return "podman"
	case "kubernetes", "k8s":
		return "kubernetes"
	case "aci":
		return "aci"
	default:
		return "docker_standalone"
	}
}

func normalizeConnectMode(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "seaport_agent", "agent", "":
		return "seaport_agent"
	case "portainer_agent":
		return "portainer_agent"
	case "docker_api", "api":
		return "docker_api"
	case "socket":
		return "socket"
	case "edge_agent", "edge":
		return "edge_agent"
	case "kubernetes_api":
		return "kubernetes_api"
	case "portainer_synced":
		return "portainer_synced"
	default:
		return "docker_api"
	}
}

// CreateEndpoint registers an infrastructure environment from the Quick Setup Wizard and returns copyable CLI commands.
func (s *Service) CreateEndpoint(ctx context.Context, req CreateEndpointRequest) (*CreateEndpointResponse, error) {
	req.Name = strings.TrimSpace(req.Name)
	req.URL = strings.TrimSpace(req.URL)
	if req.OrgID == "" || req.Name == "" {
		return nil, fmt.Errorf("org_id and name are required")
	}
	if err := s.EnsureDefaults(ctx, req.OrgID); err != nil {
		return nil, err
	}

	envType := normalizeEnvType(req.EnvType)
	connectMode := normalizeConnectMode(req.ConnectMode)
	if connectMode == "socket" && req.URL == "" {
		req.URL = "unix:///var/run/docker.sock"
	}
	if connectMode == "portainer_agent" && req.URL != "" && !strings.Contains(req.URL, "://") {
		req.URL = "tcp://" + req.URL
	}
	if connectMode == "docker_api" && req.URL != "" && !strings.Contains(req.URL, "://") {
		req.URL = "tcp://" + req.URL
	}
	if (connectMode == "seaport_agent" || connectMode == "edge_agent") && req.URL == "" {
		req.URL = "mtls+yamux://outbound-agent"
	}
	if req.URL == "" {
		return nil, fmt.Errorf("environment url / address is required")
	}

	groupID, groupName := s.resolveGroup(ctx, req.OrgID, req.GroupID, req.GroupName)
	tags := ensureUniqueStrings(req.Tags)
	s.ensureTagsExist(ctx, req.OrgID, tags)

	epID := db.NewID()
	var tlsSecretID string
	if req.TLSCACertPEM != "" || req.TLSCertPEM != "" || req.TLSKeyPEM != "" {
		if s.vault == nil {
			return nil, fmt.Errorf("vault unavailable for TLS credentials")
		}
		bundleBytes, _ := json.Marshal(tlsBundle{
			CAPEM:   req.TLSCACertPEM,
			CertPEM: req.TLSCertPEM,
			KeyPEM:  req.TLSKeyPEM,
		})
		sec, err := s.vault.SetSecret(ctx, req.OrgID, "org", req.OrgID, "endpoint_tls_"+epID, string(bundleBytes))
		if err != nil {
			return nil, fmt.Errorf("encrypt endpoint TLS bundle: %w", err)
		}
		tlsSecretID = sec.ID
		req.TLSEnabled = true
	}

	var joinToken string
	status := "pending"
	if connectMode == "seaport_agent" || connectMode == "edge_agent" {
		if s.hub != nil && req.NodeID == "" {
			tokResp, err := s.hub.CreateJoinToken(ctx, req.OrgID, sanitizeNodeName(req.Name), "runtime", s.publicURL())
			if err == nil {
				joinToken = tokResp.RawToken
			}
		} else if req.NodeID != "" {
			if req.NodeID == "local-node" || (s.hub != nil && s.hub.IsConnected(req.NodeID)) {
				status = "online"
			}
		}
	}

	// Optionally register on a linked Portainer.io server too (two-way registration)
	var portainerConnID string
	var portainerEpID int
	if req.RegisterOnPortainerConnID != "" && s.bridge != nil {
		pCreationType := 1
		switch connectMode {
		case "portainer_agent", "seaport_agent":
			pCreationType = 2
		case "edge_agent":
			pCreationType = 4
		case "kubernetes_api":
			pCreationType = 5
		}
		pGroupID := s.findPortainerGroupID(ctx, req.OrgID, req.RegisterOnPortainerConnID, groupName)
		pTagIDs := s.findPortainerTagIDs(ctx, req.OrgID, req.RegisterOnPortainerConnID, tags)
		pEp, err := s.bridge.CreatePortainerEndpoint(ctx, req.OrgID, req.RegisterOnPortainerConnID, bridge.PortainerCreateEndpointReq{
			Name:                 req.Name,
			EndpointCreationType: pCreationType,
			URL:                  req.URL,
			PublicURL:            req.PublicURL,
			GroupID:              pGroupID,
			TagIDs:               pTagIDs,
			TLS:                  req.TLSEnabled,
			TLSSkipVerify:        req.TLSSkipVerify,
			TLSSkipClientVerify:  req.TLSSkipVerify,
		})
		if err != nil {
			return nil, fmt.Errorf("register on Portainer.io: %w", err)
		}
		portainerConnID = req.RegisterOnPortainerConnID
		portainerEpID = pEp.ID
	}

	now := db.NowMillis()
	tagsJSON, _ := json.Marshal(tags)
	tlsEnabledInt := boolToInt(req.TLSEnabled)
	tlsSkipInt := boolToInt(req.TLSSkipVerify)

	if connectMode == "socket" && req.NodeID == "" {
		req.NodeID = "local-node"
	}

	_, err := s.store.Exec(ctx,
		`INSERT INTO endpoints (id, org_id, name, env_type, connect_mode, url, public_url, group_id, group_name, tags_json, status, tls_enabled, tls_skip_verify, tls_secret_id, node_id, portainer_conn_id, portainer_endpoint_id, snapshot_json, last_check_at, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '{}', ?, ?, ?)`,
		epID, req.OrgID, req.Name, envType, connectMode, req.URL, strings.TrimSpace(req.PublicURL),
		groupID, groupName, string(tagsJSON), status, tlsEnabledInt, tlsSkipInt, tlsSecretID,
		req.NodeID, portainerConnID, portainerEpID, now, now, now,
	)
	if err != nil {
		return nil, fmt.Errorf("insert endpoint: %w", err)
	}

	// Best-effort live ping for immediate socket / Docker TCP / Portainer feedback
	if connectMode == "socket" || connectMode == "docker_api" || portainerConnID != "" {
		_, _ = s.PingAndRefresh(ctx, epID)
	}

	ep, err := s.GetEndpoint(ctx, epID)
	if err != nil {
		return nil, err
	}
	cmds := s.BuildWizardCommands(envType, connectMode, req.Name, req.URL, joinToken)
	return &CreateEndpointResponse{Endpoint: ep, Commands: cmds}, nil
}

func (s *Service) UpdateEndpoint(ctx context.Context, orgID, id string, req UpdateEndpointRequest) (*types.Endpoint, error) {
	ep, err := s.GetEndpoint(ctx, id)
	if err != nil {
		return nil, err
	}
	if orgID != "" && ep.OrgID != orgID {
		return nil, sql.ErrNoRows
	}
	if strings.TrimSpace(req.Name) != "" {
		ep.Name = strings.TrimSpace(req.Name)
	}
	if req.EnvType != "" {
		ep.EnvType = normalizeEnvType(req.EnvType)
	}
	if req.ConnectMode != "" {
		ep.ConnectMode = normalizeConnectMode(req.ConnectMode)
	}
	if strings.TrimSpace(req.URL) != "" {
		ep.URL = strings.TrimSpace(req.URL)
	}
	if req.PublicURL != "" {
		ep.PublicURL = strings.TrimSpace(req.PublicURL)
	}
	if req.GroupID != "" || req.GroupName != "" {
		ep.GroupID, ep.GroupName = s.resolveGroup(ctx, ep.OrgID, req.GroupID, req.GroupName)
	}
	if req.Tags != nil {
		ep.Tags = ensureUniqueStrings(req.Tags)
		s.ensureTagsExist(ctx, ep.OrgID, ep.Tags)
	}
	if req.TLSEnabled != nil {
		ep.TLSEnabled = *req.TLSEnabled
	}
	if req.TLSSkipVerify != nil {
		ep.TLSSkipVerify = *req.TLSSkipVerify
	}
	if (req.TLSCACertPEM != "" || req.TLSCertPEM != "" || req.TLSKeyPEM != "") && s.vault != nil {
		if ep.TLSSecretID != "" {
			_ = s.vault.DeleteSecret(ctx, ep.OrgID, ep.TLSSecretID)
		}
		bundleBytes, _ := json.Marshal(tlsBundle{
			CAPEM:   req.TLSCACertPEM,
			CertPEM: req.TLSCertPEM,
			KeyPEM:  req.TLSKeyPEM,
		})
		sec, err := s.vault.SetSecret(ctx, ep.OrgID, "org", ep.OrgID, "endpoint_tls_"+ep.ID, string(bundleBytes))
		if err != nil {
			return nil, fmt.Errorf("encrypt endpoint TLS bundle: %w", err)
		}
		ep.TLSSecretID = sec.ID
		ep.TLSEnabled = true
	}

	syncPortainer := true
	if req.SyncToPortainer != nil {
		syncPortainer = *req.SyncToPortainer
	}
	if syncPortainer && ep.PortainerConnID != "" && ep.PortainerEndpointID > 0 && s.bridge != nil {
		pGroupID := s.findPortainerGroupID(ctx, ep.OrgID, ep.PortainerConnID, ep.GroupName)
		pTagIDs := s.findPortainerTagIDs(ctx, ep.OrgID, ep.PortainerConnID, ep.Tags)
		if err := s.bridge.UpdatePortainerEndpoint(ctx, ep.OrgID, ep.PortainerConnID, ep.PortainerEndpointID, bridge.PortainerUpdateEndpointReq{
			Name:      ep.Name,
			URL:       ep.URL,
			PublicURL: ep.PublicURL,
			GroupID:   pGroupID,
			TagIDs:    pTagIDs,
		}); err != nil {
			return nil, fmt.Errorf("sync update to Portainer.io: %w", err)
		}
	}

	now := db.NowMillis()
	tagsJSON, _ := json.Marshal(ep.Tags)
	_, err = s.store.Exec(ctx,
		`UPDATE endpoints SET name = ?, env_type = ?, connect_mode = ?, url = ?, public_url = ?, group_id = ?, group_name = ?,
		 tags_json = ?, tls_enabled = ?, tls_skip_verify = ?, tls_secret_id = ?, updated_at = ?
		 WHERE id = ? AND org_id = ?`,
		ep.Name, ep.EnvType, ep.ConnectMode, ep.URL, ep.PublicURL, ep.GroupID, ep.GroupName,
		string(tagsJSON), boolToInt(ep.TLSEnabled), boolToInt(ep.TLSSkipVerify), ep.TLSSecretID, now, ep.ID, ep.OrgID,
	)
	if err != nil {
		return nil, err
	}
	return s.GetEndpoint(ctx, ep.ID)
}

func (s *Service) DeleteEndpoint(ctx context.Context, orgID, id string, deleteOnPortainer bool) error {
	ep, err := s.GetEndpoint(ctx, id)
	if err != nil {
		return err
	}
	if orgID != "" && ep.OrgID != orgID {
		return sql.ErrNoRows
	}
	if deleteOnPortainer && ep.PortainerConnID != "" && ep.PortainerEndpointID > 0 && s.bridge != nil {
		if err := s.bridge.DeletePortainerEndpoint(ctx, ep.OrgID, ep.PortainerConnID, ep.PortainerEndpointID); err != nil {
			return fmt.Errorf("delete remote Portainer endpoint %d: %w", ep.PortainerEndpointID, err)
		}
	}
	if ep.TLSSecretID != "" && s.vault != nil {
		_ = s.vault.DeleteSecret(ctx, ep.OrgID, ep.TLSSecretID)
	}
	_, err = s.store.Exec(ctx, `DELETE FROM endpoints WHERE id = ? AND org_id = ?`, ep.ID, ep.OrgID)
	return err
}

func (s *Service) BulkDeleteEndpoints(ctx context.Context, orgID string, ids []string, deleteOnPortainer bool) (int, error) {
	deleted := 0
	for _, id := range ids {
		if err := s.DeleteEndpoint(ctx, orgID, id, deleteOnPortainer); err == nil {
			deleted++
		}
	}
	return deleted, nil
}

// BuildWizardCommands returns OS-specific copy-paste installation commands for Step 2 of the Quick Setup Wizard.
func (s *Service) BuildWizardCommands(envType, connectMode, name, address, joinToken string) WizardCommands {
	pubURL := s.publicURL()
	tunnelHost := "SEAPORT_HOST:8443"
	if s.cfg != nil && s.cfg.TunnelAddr != "" {
		tunnelHost = s.cfg.TunnelAddr
	}
	tok := joinToken
	if tok == "" {
		tok = "<JOIN_TOKEN_AUTO_GENERATED_ON_CONNECT>"
	}
	if connectMode == "portainer_agent" {
		if envType == "kubernetes" || envType == "kubernetes_api" {
			return WizardCommands{
				JoinToken: joinToken,
				LinuxWSL:  "kubectl apply -n portainer -f https://downloads.portainer.io/ce-latest/portainer-agent-k8s-nodeport.yaml",
				WindowsWCS: "kubectl apply -n portainer -f https://downloads.portainer.io/ce-latest/portainer-agent-k8s-lb.yaml",
			}
		}
		return WizardCommands{
			JoinToken: joinToken,
			LinuxWSL: strings.Join([]string{
				"docker run -d \\",
				"  -p 9001:9001 \\",
				"  --name portainer_agent \\",
				"  --restart=always \\",
				"  -v /var/run/docker.sock:/var/run/docker.sock \\",
				"  -v /var/lib/docker/volumes:/var/lib/docker/volumes \\",
				"  -v /:/host \\",
				"  portainer/agent:2.21.5",
			}, "\n"),
			WindowsWCS: strings.Join([]string{
				"docker run -d `",
				"  -p 9001:9001 `",
				"  --name portainer_agent `",
				"  --restart=always `",
				"  -v //./pipe/docker_engine://./pipe/docker_engine `",
				"  -v C:\\ProgramData\\docker\\volumes:C:\\ProgramData\\docker\\volumes `",
				"  portainer/agent:2.21.5",
			}, "\n"),
		}
	}
	if connectMode == "socket" {
		return WizardCommands{
			LinuxWSL:   "unix:///var/run/docker.sock  # Mounted directly into Compose Seaport container/host",
			WindowsWCS: "npipe:////./pipe/docker_engine  # Docker Desktop Windows Named Pipe",
		}
	}
	if connectMode == "docker_api" {
		return WizardCommands{
			LinuxWSL:   fmt.Sprintf("# Enable Docker TLS API (port 2376) on %s and paste ca.pem / cert.pem / key.pem below.\ndockerd -H unix:///var/run/docker.sock -H tcp://0.0.0.0:2376 --tlsverify", addressOrDefault(address, "0.0.0.0")),
			WindowsWCS: fmt.Sprintf("# Enable Docker Engine TLS on TCP 2376 on %s (or expose via Outbound Seaport Agent instead for zero open ports).", addressOrDefault(address, "10.0.0.10")),
		}
	}
	if connectMode == "kubernetes_api" {
		return WizardCommands{
			LinuxWSL:   "kubectl cluster-info && kubectl get nodes -o wide",
			WindowsWCS: "kubectl cluster-info ; kubectl get nodes -o wide",
		}
	}
	// Default: seaport_agent / edge_agent (zero-inbound-port Outbound mTLS + yamux)
	nodeLabel := sanitizeNodeName(name)
	if nodeLabel == "" {
		nodeLabel = "docker-node-01"
	}
	return WizardCommands{
		JoinToken: joinToken,
		LinuxWSL: strings.Join([]string{
			fmt.Sprintf("curl -fsSL '%s/api/v1/nodes/install.sh?token=%s' | sudo sh", pubURL, tok),
			"# Or run as Docker container:",
			"docker run -d \\",
			"  --name seaport-agent \\",
			"  --restart=always \\",
			fmt.Sprintf("  -e SEAPORT_CONTROL_URL='%s' \\", pubURL),
			fmt.Sprintf("  -e SEAPORT_TUNNEL_ADDR='%s' \\", tunnelHost),
			fmt.Sprintf("  -e SEAPORT_JOIN_TOKEN='%s' \\", tok),
			fmt.Sprintf("  -e SEAPORT_NODE_NAME='%s' \\", nodeLabel),
			"  -v /var/run/docker.sock:/var/run/docker.sock \\",
			"  -v /opt/stacks:/opt/stacks \\",
			"  ghcr.io/kingpac-dev/seaport-agent:latest",
		}, "\n"),
		WindowsWCS: strings.Join([]string{
			"docker run -d `",
			"  --name seaport-agent `",
			"  --restart=always `",
			fmt.Sprintf("  -e SEAPORT_CONTROL_URL='%s' `", pubURL),
			fmt.Sprintf("  -e SEAPORT_TUNNEL_ADDR='%s' `", tunnelHost),
			fmt.Sprintf("  -e SEAPORT_JOIN_TOKEN='%s' `", tok),
			fmt.Sprintf("  -e SEAPORT_NODE_NAME='%s' `", nodeLabel),
			"  -v //./pipe/docker_engine://./pipe/docker_engine `",
			"  ghcr.io/kingpac-dev/seaport-agent:latest",
		}, "\n"),
	}
}

// --- Portainer.io Environment Sync ---

// SyncFromPortainer imports & updates Endpoint Groups, Tags, and Environments from one or all linked Portainer.io servers.
func (s *Service) SyncFromPortainer(ctx context.Context, orgID, connID string) (*SyncSummary, error) {
	if s.bridge == nil {
		return nil, fmt.Errorf("portainer bridge unavailable")
	}
	if err := s.EnsureDefaults(ctx, orgID); err != nil {
		return nil, err
	}
	conns, err := s.bridge.ListConnections(ctx, orgID)
	if err != nil {
		return nil, err
	}
	summary := &SyncSummary{}
	for _, c := range conns {
		if connID != "" && c.ID != connID {
			continue
		}
		summary.ConnectionsScanned++
		if err := s.syncSinglePortainerConn(ctx, orgID, c, summary); err != nil {
			summary.Errors = append(summary.Errors, fmt.Sprintf("%s: %v", c.Name, err))
		}
	}
	return summary, nil
}

func (s *Service) syncSinglePortainerConn(ctx context.Context, orgID string, conn types.PortainerConnection, summary *SyncSummary) error {
	now := db.NowMillis()

	// 1. Sync Groups (/api/endpoint_groups)
	pGroups, err := s.bridge.ListEndpointGroups(ctx, orgID, conn.ID)
	groupByPortainerID := map[int]struct{ id, name string }{}
	if err == nil {
		for _, pg := range pGroups {
			name := strings.TrimSpace(pg.Name)
			if name == "" {
				continue
			}
			_, err := s.store.Exec(ctx,
				`INSERT INTO endpoint_groups (id, org_id, name, description, tags_json, portainer_conn_id, portainer_group_id, created_at)
				 VALUES (?, ?, ?, ?, '[]', ?, ?, ?)
				 ON CONFLICT(org_id, name) DO UPDATE SET
				 description = CASE WHEN excluded.description != '' THEN excluded.description ELSE endpoint_groups.description END,
				 portainer_conn_id = excluded.portainer_conn_id,
				 portainer_group_id = excluded.portainer_group_id`,
				db.NewID(), orgID, name, pg.Description, conn.ID, pg.ID, now,
			)
			if err == nil {
				gid := s.findGroupIDByName(ctx, orgID, name)
				groupByPortainerID[pg.ID] = struct{ id, name string }{id: gid, name: name}
				summary.GroupsSynced++
			}
		}
	}

	// 2. Sync Tags (/api/tags)
	pTags, err := s.bridge.ListTags(ctx, orgID, conn.ID)
	tagByPortainerID := map[int]string{}
	if err == nil {
		for _, pt := range pTags {
			tid := pt.EffectiveID()
			name := strings.TrimSpace(pt.Name)
			if name == "" {
				continue
			}
			tagByPortainerID[tid] = name
			_, err := s.store.Exec(ctx,
				`INSERT INTO endpoint_tags (id, org_id, name, portainer_conn_id, portainer_tag_id, created_at)
				 VALUES (?, ?, ?, ?, ?, ?)
				 ON CONFLICT(org_id, name) DO UPDATE SET
				 portainer_conn_id = excluded.portainer_conn_id,
				 portainer_tag_id = excluded.portainer_tag_id`,
				db.NewID(), orgID, name, conn.ID, tid, now,
			)
			if err == nil {
				summary.TagsSynced++
			}
		}
	}

	// 3. Sync Endpoints (/api/endpoints)
	pEndpoints, err := s.bridge.ListEndpoints(ctx, orgID, conn.ID)
	if err != nil {
		return err
	}
	for _, pe := range pEndpoints {
		envType, connectMode := mapPortainerEndpointType(pe.Type, pe.URL, pe.Snapshots)
		groupID, groupName := s.resolveGroup(ctx, orgID, "", "Unassigned")
		if grp, ok := groupByPortainerID[pe.GroupID]; ok {
			groupID, groupName = grp.id, grp.name
		}
		tagNames := make([]string, 0, len(pe.TagIDs))
		for _, tid := range pe.TagIDs {
			if tn, ok := tagByPortainerID[tid]; ok {
				tagNames = append(tagNames, tn)
			}
		}
		tagNames = ensureUniqueStrings(tagNames)
		tagsJSON, _ := json.Marshal(tagNames)

		status := "online"
		if pe.Status == 2 {
			status = "offline"
		}

		var snap types.EndpointSnapshot
		if len(pe.Snapshots) > 0 {
			ps := pe.Snapshots[0]
			snap = types.EndpointSnapshot{
				RunningContainers: ps.RunningContainerCount,
				StoppedContainers: ps.StoppedContainerCount,
				HealthyContainers: ps.HealthyContainerCount,
				StackCount:        ps.StackCount,
				ImageCount:        ps.ImageCount,
				VolumeCount:       ps.VolumeCount,
				CPUCores:          ps.TotalCPU,
				MemoryBytes:       ps.TotalMemory,
				Version:           ps.DockerVersion,
				Swarm:             ps.Swarm,
			}
		} else if len(pe.Kubernetes.Snapshots) > 0 {
			ks := pe.Kubernetes.Snapshots[0]
			snap = types.EndpointSnapshot{
				CPUCores:    ks.TotalCPU,
				MemoryBytes: ks.TotalMemory,
				Version:     ks.KubernetesVersion,
			}
		}
		snapJSON, _ := json.Marshal(snap)

		var existingID string
		err := s.store.QueryRow(ctx,
			`SELECT id FROM endpoints WHERE org_id = ? AND portainer_conn_id = ? AND portainer_endpoint_id = ? LIMIT 1`,
			orgID, conn.ID, pe.ID,
		).Scan(&existingID)
		if err == nil && existingID != "" {
			_, err = s.store.Exec(ctx,
				`UPDATE endpoints SET name = ?, env_type = ?, connect_mode = ?, url = ?, public_url = ?, group_id = ?, group_name = ?,
				 tags_json = ?, status = ?, snapshot_json = ?, last_check_at = ?, updated_at = ?
				 WHERE id = ?`,
				pe.Name, envType, connectMode, pe.URL, pe.PublicURL, groupID, groupName,
				string(tagsJSON), status, string(snapJSON), now, now, existingID,
			)
		} else {
			_, err = s.store.Exec(ctx,
				`INSERT INTO endpoints (id, org_id, name, env_type, connect_mode, url, public_url, group_id, group_name, tags_json, status, tls_enabled, tls_skip_verify, tls_secret_id, node_id, portainer_conn_id, portainer_endpoint_id, snapshot_json, last_check_at, created_at, updated_at)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 0, '', '', ?, ?, ?, ?, ?, ?)`,
				db.NewID(), orgID, pe.Name, envType, connectMode, pe.URL, pe.PublicURL, groupID, groupName,
				string(tagsJSON), status, conn.ID, pe.ID, string(snapJSON), now, now, now,
			)
		}
		if err != nil {
			return err
		}
		summary.EndpointsSynced++
	}
	return nil
}

func mapPortainerEndpointType(pType int, epURL string, snaps []bridge.PortainerSnapshot) (envType, connectMode string) {
	switch pType {
	case 5, 6:
		return "kubernetes", "portainer_synced"
	case 3:
		return "aci", "portainer_synced"
	default:
		if len(snaps) > 0 && snaps[0].Swarm {
			return "docker_swarm", "portainer_synced"
		}
		if strings.HasPrefix(epURL, "unix://") || strings.HasPrefix(epURL, "npipe://") {
			return "docker_standalone", "portainer_synced"
		}
		return "docker_standalone", "portainer_synced"
	}
}

func (s *Service) findPortainerGroupID(ctx context.Context, orgID, connID, groupName string) int {
	var pid int
	_ = s.store.QueryRow(ctx,
		`SELECT portainer_group_id FROM endpoint_groups WHERE org_id = ? AND portainer_conn_id = ? AND LOWER(name) = LOWER(?) LIMIT 1`,
		orgID, connID, groupName,
	).Scan(&pid)
	if pid > 0 || s.bridge == nil {
		return pid
	}
	if pGroups, err := s.bridge.ListEndpointGroups(ctx, orgID, connID); err == nil {
		for _, pg := range pGroups {
			if strings.EqualFold(pg.Name, groupName) {
				return pg.ID
			}
		}
	}
	return 0
}

func (s *Service) findPortainerTagIDs(ctx context.Context, orgID, connID string, tagNames []string) []int {
	if len(tagNames) == 0 || s.bridge == nil {
		return nil
	}
	pTags, err := s.bridge.ListTags(ctx, orgID, connID)
	if err != nil {
		return nil
	}
	byName := map[string]int{}
	for _, pt := range pTags {
		byName[strings.ToLower(pt.Name)] = pt.EffectiveID()
	}
	var out []int
	for _, tn := range tagNames {
		if id, ok := byName[strings.ToLower(tn)]; ok && id > 0 {
			out = append(out, id)
		} else if created, err := s.bridge.CreateTag(ctx, orgID, connID, tn); err == nil && created.EffectiveID() > 0 {
			out = append(out, created.EffectiveID())
		}
	}
	return out
}

// --- Per-Endpoint Access Policies (Manage access + CWE-639 Guard) ---

func (s *Service) ListAccess(ctx context.Context, endpointID string) ([]types.EndpointAccessPolicy, error) {
	rows, err := s.store.Query(ctx,
		`SELECT ea.id, ea.endpoint_id, ea.user_id, u.email, u.display_name, ea.role, ea.created_at
		 FROM endpoint_access ea
		 JOIN users u ON u.id = ea.user_id
		 WHERE ea.endpoint_id = ?
		 ORDER BY u.email ASC`, endpointID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []types.EndpointAccessPolicy{}
	for rows.Next() {
		var p types.EndpointAccessPolicy
		if err := rows.Scan(&p.ID, &p.EndpointID, &p.UserID, &p.UserEmail, &p.UserDisplayName, &p.Role, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Service) SetAccess(ctx context.Context, endpointID string, entries []AccessEntryInput) ([]types.EndpointAccessPolicy, error) {
	if _, err := s.store.Exec(ctx, `DELETE FROM endpoint_access WHERE endpoint_id = ?`, endpointID); err != nil {
		return nil, err
	}
	now := db.NowMillis()
	for _, e := range entries {
		if strings.TrimSpace(e.UserID) == "" {
			continue
		}
		role := normalizeEndpointRole(e.Role)
		_, err := s.store.Exec(ctx,
			`INSERT INTO endpoint_access (id, endpoint_id, user_id, role, created_at)
			 VALUES (?, ?, ?, ?, ?)
			 ON CONFLICT(endpoint_id, user_id) DO UPDATE SET role = excluded.role`,
			db.NewID(), endpointID, e.UserID, role, now,
		)
		if err != nil {
			return nil, err
		}
	}
	return s.ListAccess(ctx, endpointID)
}

func normalizeEndpointRole(r string) string {
	switch strings.ToLower(strings.TrimSpace(r)) {
	case "endpoint_admin", "admin":
		return "endpoint_admin"
	case "operator":
		return "operator"
	case "helpdesk":
		return "helpdesk"
	default:
		return "read_only"
	}
}

// AuthorizeEndpoint enforces Casbin org RBAC + per-endpoint Manage Access policies (prevents CWE-639 IDOR).
// action: "read" | "operate" | "admin"
func (s *Service) AuthorizeEndpoint(ctx context.Context, claims *auth.Claims, rbac *auth.RBAC, endpointID, action string) (*types.Endpoint, bool, error) {
	if claims == nil {
		return nil, false, nil
	}
	ep, err := s.GetEndpoint(ctx, endpointID)
	if err != nil {
		return nil, false, err
	}
	if claims.IsSuperAdmin {
		return ep, true, nil
	}
	if rbac != nil && rbac.Enforce(claims, ep.OrgID, "*", "*", "endpoint/"+ep.ID, "write") {
		return ep, true, nil
	}
	// Check explicit per-endpoint Manage Access grants
	var grantRole string
	err = s.store.QueryRow(ctx,
		`SELECT role FROM endpoint_access WHERE endpoint_id = ? AND user_id = ?`,
		ep.ID, claims.UserID,
	).Scan(&grantRole)
	if err == nil && grantRole != "" {
		return ep, endpointRoleAllows(grantRole, action), nil
	}
	if ep.Restricted {
		// Endpoint has explicit Manage Access entries, so users without a grant are denied (even for read)
		return ep, false, nil
	}
	// Unrestricted within org: fall back to org-level Casbin RBAC
	if rbac == nil {
		return ep, false, nil
	}
	rbacAct := "read"
	if action == "operate" || action == "admin" {
		rbacAct = "write"
	}
	return ep, rbac.Enforce(claims, ep.OrgID, "*", "*", "endpoint/"+ep.ID, rbacAct), nil
}

func endpointRoleAllows(role, action string) bool {
	switch role {
	case "endpoint_admin":
		return true
	case "operator":
		return action == "read" || action == "operate"
	case "helpdesk", "read_only":
		return action == "read"
	default:
		return false
	}
}

// --- Unified Live Resource Router (Socket / Outbound mTLS Agent / Direct Docker API / Portainer Proxy) ---

func (s *Service) directMobyForEndpoint(ctx context.Context, ep *types.Endpoint) (*engine.MobyEngine, error) {
	var tlsCfg *tls.Config
	if ep.TLSEnabled {
		tlsCfg = &tls.Config{
			MinVersion:         tls.VersionTLS12,
			InsecureSkipVerify: ep.TLSSkipVerify,
		}
		if ep.TLSSecretID != "" && s.vault != nil {
			raw, err := s.vault.GetSecretDecrypted(ctx, ep.TLSSecretID)
			if err != nil {
				return nil, fmt.Errorf("decrypt endpoint TLS secret: %w", err)
			}
			var b tlsBundle
			if err := json.Unmarshal([]byte(raw), &b); err == nil {
				if b.CAPEM != "" {
					pool := x509.NewCertPool()
					if pool.AppendCertsFromPEM([]byte(b.CAPEM)) {
						tlsCfg.RootCAs = pool
					}
				}
				if b.CertPEM != "" && b.KeyPEM != "" {
					cert, cerr := tls.X509KeyPair([]byte(b.CertPEM), []byte(b.KeyPEM))
					if cerr != nil {
						return nil, fmt.Errorf("parse endpoint client certificate: %w", cerr)
					}
					tlsCfg.Certificates = []tls.Certificate{cert}
				}
			}
		}
	}
	return engine.NewMobyEngineWithConfig(ep.URL, tlsCfg)
}

func (s *Service) PingAndRefresh(ctx context.Context, endpointID string) (*types.Endpoint, error) {
	ep, err := s.GetEndpoint(ctx, endpointID)
	if err != nil {
		return nil, err
	}
	now := db.NowMillis()
	status := "online"
	snap := ep.Snapshot

	switch {
	case ep.PortainerConnID != "" && ep.PortainerEndpointID > 0:
		if ep.EnvType == "kubernetes" {
			if nss, kerr := s.bridge.ProxyKubernetesNamespaces(ctx, ep.OrgID, ep.PortainerConnID, ep.PortainerEndpointID); kerr != nil {
				status = "offline"
			} else {
				snap.StackCount = len(nss)
			}
		} else {
			if ver, perr := s.bridge.ProxyDockerPing(ctx, ep.OrgID, ep.PortainerConnID, ep.PortainerEndpointID); perr != nil {
				status = "offline"
			} else {
				snap.Version = ver
				if ctrs, cerr := s.bridge.ProxyDockerContainersSummary(ctx, ep.OrgID, ep.PortainerConnID, ep.PortainerEndpointID); cerr == nil {
					updateSnapshotCounts(&snap, ctrs)
				}
			}
		}

	case ep.ConnectMode == "socket" && (ep.NodeID == "" || ep.NodeID == "local-node"):
		var eng engine.EngineAPI
		var temp *engine.MobyEngine
		if s.localAgent != nil && s.localAgent.Engine != nil {
			eng = s.localAgent.Engine
		} else {
			temp, err = s.directMobyForEndpoint(ctx, ep)
			if err == nil {
				eng = temp
				defer temp.Close()
			}
		}
		if eng == nil {
			status = "offline"
		} else if ver, perr := eng.Ping(ctx); perr != nil {
			status = "offline"
		} else {
			snap.Version = ver
			if ctrs, cerr := eng.ListContainers(ctx, true); cerr == nil {
				updateSnapshotCounts(&snap, ctrs)
			}
		}

	case ep.NodeID != "" && ep.NodeID != "local-node" && s.hub != nil:
		var pingOut map[string]any
		if err := s.hub.CallRPC(ctx, ep.NodeID, "ping", struct{}{}, &pingOut); err != nil {
			status = "offline"
		} else {
			if dv, ok := pingOut["docker_api_version"].(string); ok && dv != "" {
				snap.Version = dv
			}
			var ctrs []types.ContainerSummary
			if err := s.hub.CallRPC(ctx, ep.NodeID, "docker.containers", struct{}{}, &ctrs); err == nil {
				updateSnapshotCounts(&snap, ctrs)
			}
		}

	default:
		eng, cerr := s.directMobyForEndpoint(ctx, ep)
		if cerr != nil {
			status = "offline"
		} else {
			defer eng.Close()
			if ver, perr := eng.Ping(ctx); perr != nil {
				status = "offline"
			} else {
				snap.Version = ver
				if ctrs, lerr := eng.ListContainers(ctx, true); lerr == nil {
					updateSnapshotCounts(&snap, ctrs)
				}
			}
		}
	}

	snapJSON, _ := json.Marshal(snap)
	_, _ = s.store.Exec(ctx,
		`UPDATE endpoints SET status = ?, snapshot_json = ?, last_check_at = ?, updated_at = ? WHERE id = ?`,
		status, string(snapJSON), now, now, ep.ID,
	)
	return s.GetEndpoint(ctx, ep.ID)
}

func updateSnapshotCounts(snap *types.EndpointSnapshot, ctrs []types.ContainerSummary) {
	running, stopped := 0, 0
	for _, c := range ctrs {
		if strings.EqualFold(c.State, "running") {
			running++
		} else {
			stopped++
		}
	}
	snap.RunningContainers = running
	snap.StoppedContainers = stopped
}

func (s *Service) ListContainers(ctx context.Context, ep *types.Endpoint) ([]types.ContainerSummary, error) {
	switch {
	case ep.PortainerConnID != "" && ep.PortainerEndpointID > 0:
		return s.bridge.ProxyDockerContainersSummary(ctx, ep.OrgID, ep.PortainerConnID, ep.PortainerEndpointID)
	case ep.ConnectMode == "socket" && (ep.NodeID == "" || ep.NodeID == "local-node"):
		if s.localAgent != nil && s.localAgent.Engine != nil {
			return s.localAgent.Engine.ListContainers(ctx, true)
		}
		eng, err := s.directMobyForEndpoint(ctx, ep)
		if err != nil {
			return nil, err
		}
		defer eng.Close()
		return eng.ListContainers(ctx, true)
	case ep.NodeID != "" && ep.NodeID != "local-node" && s.hub != nil:
		var out []types.ContainerSummary
		err := s.hub.CallRPC(ctx, ep.NodeID, "docker.containers", struct{}{}, &out)
		return out, err
	default:
		eng, err := s.directMobyForEndpoint(ctx, ep)
		if err != nil {
			return nil, err
		}
		defer eng.Close()
		return eng.ListContainers(ctx, true)
	}
}

func (s *Service) ContainerAction(ctx context.Context, ep *types.Endpoint, containerID, action string) error {
	switch {
	case ep.PortainerConnID != "" && ep.PortainerEndpointID > 0:
		return s.bridge.ProxyDockerAction(ctx, ep.OrgID, ep.PortainerConnID, ep.PortainerEndpointID, containerID, action)
	case ep.NodeID != "" && ep.NodeID != "local-node" && s.hub != nil:
		return s.hub.CallRPC(ctx, ep.NodeID, "docker.container_action", map[string]string{"id": containerID, "action": action}, nil)
	default:
		eng, err := s.resolveLocalOrDirectEngine(ctx, ep)
		if err != nil {
			return err
		}
		if eng != s.localAgentEngine() {
			defer eng.Close()
		}
		switch action {
		case "start":
			return eng.StartContainer(ctx, containerID)
		case "stop":
			return eng.StopContainer(ctx, containerID)
		case "restart":
			return eng.RestartContainer(ctx, containerID)
		case "remove":
			return eng.RemoveContainer(ctx, containerID, true)
		default:
			return fmt.Errorf("unsupported action %q", action)
		}
	}
}

func (s *Service) ContainerLogs(ctx context.Context, ep *types.Endpoint, containerID, tail string) (string, error) {
	if ep.PortainerConnID != "" && ep.PortainerEndpointID > 0 {
		return s.bridge.ProxyDockerContainerLogs(ctx, ep.OrgID, ep.PortainerConnID, ep.PortainerEndpointID, containerID, tail)
	}
	eng, err := s.resolveLocalOrDirectEngine(ctx, ep)
	if err != nil {
		return "", err
	}
	if eng != s.localAgentEngine() {
		defer eng.Close()
	}
	rc, _, err := eng.ContainerLogs(ctx, containerID, false, tail)
	if err != nil {
		return "", err
	}
	defer rc.Close()
	buf := make([]byte, 512*1024)
	n, _ := rc.Read(buf)
	return string(buf[:n]), nil
}

func (s *Service) ListImages(ctx context.Context, ep *types.Endpoint) ([]types.ImageSummary, error) {
	if ep.PortainerConnID != "" && ep.PortainerEndpointID > 0 {
		return s.bridge.ProxyDockerImagesSummary(ctx, ep.OrgID, ep.PortainerConnID, ep.PortainerEndpointID)
	}
	if ep.NodeID != "" && ep.NodeID != "local-node" && s.hub != nil {
		var out []types.ImageSummary
		err := s.hub.CallRPC(ctx, ep.NodeID, "docker.images", struct{}{}, &out)
		return out, err
	}
	eng, err := s.resolveLocalOrDirectEngine(ctx, ep)
	if err != nil {
		return nil, err
	}
	if eng != s.localAgentEngine() {
		defer eng.Close()
	}
	return eng.ListImages(ctx)
}

func (s *Service) PullImage(ctx context.Context, ep *types.Endpoint, imageRef string) error {
	if ep.PortainerConnID != "" && ep.PortainerEndpointID > 0 {
		return s.bridge.ProxyDockerPullImage(ctx, ep.OrgID, ep.PortainerConnID, ep.PortainerEndpointID, imageRef)
	}
	if ep.NodeID != "" && ep.NodeID != "local-node" && s.hub != nil {
		return s.hub.CallRPC(ctx, ep.NodeID, "docker.image_pull", map[string]string{"image": imageRef}, nil)
	}
	eng, err := s.resolveLocalOrDirectEngine(ctx, ep)
	if err != nil {
		return err
	}
	if eng != s.localAgentEngine() {
		defer eng.Close()
	}
	return eng.PullImage(ctx, imageRef)
}

func (s *Service) RemoveImage(ctx context.Context, ep *types.Endpoint, imageID string) error {
	if ep.PortainerConnID != "" && ep.PortainerEndpointID > 0 {
		return s.bridge.ProxyDockerRemoveImage(ctx, ep.OrgID, ep.PortainerConnID, ep.PortainerEndpointID, imageID)
	}
	if ep.NodeID != "" && ep.NodeID != "local-node" && s.hub != nil {
		return s.hub.CallRPC(ctx, ep.NodeID, "docker.image_remove", map[string]string{"id": imageID}, nil)
	}
	eng, err := s.resolveLocalOrDirectEngine(ctx, ep)
	if err != nil {
		return err
	}
	if eng != s.localAgentEngine() {
		defer eng.Close()
	}
	return eng.RemoveImage(ctx, imageID, true)
}

func (s *Service) ListVolumes(ctx context.Context, ep *types.Endpoint) ([]types.VolumeSummary, error) {
	if ep.PortainerConnID != "" && ep.PortainerEndpointID > 0 {
		return s.bridge.ProxyDockerVolumesSummary(ctx, ep.OrgID, ep.PortainerConnID, ep.PortainerEndpointID)
	}
	if ep.NodeID != "" && ep.NodeID != "local-node" && s.hub != nil {
		var out []types.VolumeSummary
		err := s.hub.CallRPC(ctx, ep.NodeID, "docker.volumes", struct{}{}, &out)
		return out, err
	}
	eng, err := s.resolveLocalOrDirectEngine(ctx, ep)
	if err != nil {
		return nil, err
	}
	if eng != s.localAgentEngine() {
		defer eng.Close()
	}
	return eng.ListVolumes(ctx)
}

func (s *Service) CreateVolume(ctx context.Context, ep *types.Endpoint, name, driver string) (types.VolumeSummary, error) {
	if ep.PortainerConnID != "" && ep.PortainerEndpointID > 0 {
		return s.bridge.ProxyDockerCreateVolume(ctx, ep.OrgID, ep.PortainerConnID, ep.PortainerEndpointID, name, driver)
	}
	if ep.NodeID != "" && ep.NodeID != "local-node" && s.hub != nil {
		var out types.VolumeSummary
		err := s.hub.CallRPC(ctx, ep.NodeID, "docker.volume_create", map[string]string{"name": name, "driver": driver}, &out)
		return out, err
	}
	eng, err := s.resolveLocalOrDirectEngine(ctx, ep)
	if err != nil {
		return types.VolumeSummary{}, err
	}
	if eng != s.localAgentEngine() {
		defer eng.Close()
	}
	return eng.CreateVolume(ctx, name, driver)
}

func (s *Service) RemoveVolume(ctx context.Context, ep *types.Endpoint, name string) error {
	if ep.PortainerConnID != "" && ep.PortainerEndpointID > 0 {
		return s.bridge.ProxyDockerRemoveVolume(ctx, ep.OrgID, ep.PortainerConnID, ep.PortainerEndpointID, name)
	}
	if ep.NodeID != "" && ep.NodeID != "local-node" && s.hub != nil {
		return s.hub.CallRPC(ctx, ep.NodeID, "docker.volume_remove", map[string]string{"name": name}, nil)
	}
	eng, err := s.resolveLocalOrDirectEngine(ctx, ep)
	if err != nil {
		return err
	}
	if eng != s.localAgentEngine() {
		defer eng.Close()
	}
	return eng.RemoveVolume(ctx, name, false)
}

func (s *Service) ListNetworks(ctx context.Context, ep *types.Endpoint) ([]types.NetworkSummary, error) {
	if ep.PortainerConnID != "" && ep.PortainerEndpointID > 0 {
		return s.bridge.ProxyDockerNetworksSummary(ctx, ep.OrgID, ep.PortainerConnID, ep.PortainerEndpointID)
	}
	if ep.NodeID != "" && ep.NodeID != "local-node" && s.hub != nil {
		var out []types.NetworkSummary
		err := s.hub.CallRPC(ctx, ep.NodeID, "docker.networks", struct{}{}, &out)
		return out, err
	}
	eng, err := s.resolveLocalOrDirectEngine(ctx, ep)
	if err != nil {
		return nil, err
	}
	if eng != s.localAgentEngine() {
		defer eng.Close()
	}
	return eng.ListNetworks(ctx)
}

func (s *Service) CreateNetwork(ctx context.Context, ep *types.Endpoint, name, driver string, internal bool) (string, error) {
	if ep.PortainerConnID != "" && ep.PortainerEndpointID > 0 {
		return s.bridge.ProxyDockerCreateNetwork(ctx, ep.OrgID, ep.PortainerConnID, ep.PortainerEndpointID, name, driver, internal)
	}
	if ep.NodeID != "" && ep.NodeID != "local-node" && s.hub != nil {
		var res struct {
			ID string `json:"id"`
		}
		err := s.hub.CallRPC(ctx, ep.NodeID, "docker.network_create", map[string]any{"name": name, "driver": driver, "internal": internal}, &res)
		return res.ID, err
	}
	eng, err := s.resolveLocalOrDirectEngine(ctx, ep)
	if err != nil {
		return "", err
	}
	if eng != s.localAgentEngine() {
		defer eng.Close()
	}
	return eng.CreateNetwork(ctx, name, driver, internal)
}

func (s *Service) RemoveNetwork(ctx context.Context, ep *types.Endpoint, netID string) error {
	if ep.PortainerConnID != "" && ep.PortainerEndpointID > 0 {
		return s.bridge.ProxyDockerRemoveNetwork(ctx, ep.OrgID, ep.PortainerConnID, ep.PortainerEndpointID, netID)
	}
	if ep.NodeID != "" && ep.NodeID != "local-node" && s.hub != nil {
		return s.hub.CallRPC(ctx, ep.NodeID, "docker.network_remove", map[string]string{"id": netID}, nil)
	}
	eng, err := s.resolveLocalOrDirectEngine(ctx, ep)
	if err != nil {
		return err
	}
	if eng != s.localAgentEngine() {
		defer eng.Close()
	}
	return eng.RemoveNetwork(ctx, netID)
}

func (s *Service) ListK8sNamespaces(ctx context.Context, ep *types.Endpoint) ([]types.K8sNamespaceSummary, error) {
	if ep.PortainerConnID != "" && ep.PortainerEndpointID > 0 {
		return s.bridge.ProxyKubernetesNamespaces(ctx, ep.OrgID, ep.PortainerConnID, ep.PortainerEndpointID)
	}
	return []types.K8sNamespaceSummary{}, fmt.Errorf("kubernetes namespace inspection requires a linked Portainer.io or Kubernetes API endpoint")
}

func (s *Service) localAgentEngine() engine.EngineAPI {
	if s.localAgent == nil {
		return nil
	}
	return s.localAgent.Engine
}

func (s *Service) resolveLocalOrDirectEngine(ctx context.Context, ep *types.Endpoint) (engine.EngineAPI, error) {
	if ep.ConnectMode == "socket" && (ep.NodeID == "" || ep.NodeID == "local-node") && s.localAgent != nil && s.localAgent.Engine != nil {
		return s.localAgent.Engine, nil
	}
	return s.directMobyForEndpoint(ctx, ep)
}

func (s *Service) ensureTagsExist(ctx context.Context, orgID string, tags []string) {
	now := db.NowMillis()
	for _, t := range tags {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		_, _ = s.store.Exec(ctx,
			`INSERT INTO endpoint_tags (id, org_id, name, portainer_conn_id, portainer_tag_id, created_at)
			 VALUES (?, ?, ?, '', 0, ?)
			 ON CONFLICT(org_id, name) DO NOTHING`,
			db.NewID(), orgID, t, now,
		)
	}
}

func (s *Service) publicURL() string {
	if s.cfg != nil && s.cfg.PublicURL != "" {
		return strings.TrimRight(s.cfg.PublicURL, "/")
	}
	return "http://localhost:8080"
}

func sanitizeNodeName(name string) string {
	var b strings.Builder
	for _, ch := range strings.ToLower(strings.TrimSpace(name)) {
		if (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '_' {
			b.WriteRune(ch)
		} else if ch == ' ' || ch == '.' {
			b.WriteRune('-')
		}
	}
	out := strings.Trim(b.String(), "-_")
	if len(out) > 48 {
		out = out[:48]
	}
	if out == "" {
		return "seaport-node"
	}
	return out
}

func ensureUniqueStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		k := strings.ToLower(v)
		if !seen[k] {
			seen[k] = true
			out = append(out, v)
		}
	}
	return out
}

func addressOrDefault(v, def string) string {
	if strings.TrimSpace(v) == "" {
		return def
	}
	return v
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ParseErrIsNotFound reports whether an error indicates a missing DB record.
func ParseErrIsNotFound(err error) bool {
	return errors.Is(err, sql.ErrNoRows)
}
