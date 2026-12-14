package bridge

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/vault"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
	"gopkg.in/yaml.v3"
)

// PortainerEndpoint represents an Environment returned by Portainer /api/endpoints.
type PortainerEndpoint struct {
	ID   int    `json:"Id"`
	Name string `json:"Name"`
	Type int    `json:"Type"`
	URL  string `json:"URL"`
	Status int  `json:"Status"`
}

// PortainerStack represents a Stack returned by Portainer /api/stacks.
type PortainerStack struct {
	ID         int               `json:"Id"`
	Name       string            `json:"Name"`
	Type       int               `json:"Type"` // 1 = Swarm, 2 = Compose, 3 = Kubernetes
	EndpointID int               `json:"EndpointId"`
	Status     int               `json:"Status"` // 1 = Active, 2 = Inactive
	Env        []PortainerEnvVar `json:"Env"`
}

type PortainerEnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// StackFileWriter abstracts writing File-First stack files to a target Host Agent (local or mTLS tunnel).
type StackFileWriter interface {
	WriteStackFiles(ctx context.Context, nodeID, projectSlug, stackName string, files types.StackFiles) (diskPath string, err error)
}

// Service implements Portainer.io Co-existence API Proxy, Dry-Run Migration Audit, and Guided File-First Takeover.
type Service struct {
	store            *db.DB
	vault            *vault.Vault
	allowPrivateURLs bool
}

func NewService(store *db.DB, v *vault.Vault, allowPrivateURLs bool) *Service {
	return &Service{
		store:            store,
		vault:            v,
		allowPrivateURLs: allowPrivateURLs,
	}
}

// Connect saves a Portainer.io server connection with its X-API-Key encrypted in the Envelope Vault.
func (s *Service) Connect(ctx context.Context, orgID, name, baseURL, apiKey string, allowInsecureTLS bool) (*types.PortainerConnection, error) {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if err := security.ValidateExternalURL(baseURL, s.allowPrivateURLs || allowInsecureTLS); err != nil {
		return nil, fmt.Errorf("invalid portainer url: %w", err)
	}
	if name == "" || apiKey == "" {
		return nil, fmt.Errorf("name and api_key are required")
	}

	connID := db.NewID()
	secItem, err := s.vault.SetSecret(ctx, orgID, "org", orgID, "portainer_api_key_"+connID, apiKey)
	if err != nil {
		return nil, fmt.Errorf("encrypt portainer api key: %w", err)
	}

	// Verify live connectivity
	status := "connected"
	hc := buildClient(allowInsecureTLS)
	if _, err := doPortainerReq(ctx, hc, baseURL, apiKey, http.MethodGet, "/api/endpoints", nil); err != nil {
		status = "unreachable"
	}

	insecureInt := 0
	if allowInsecureTLS {
		insecureInt = 1
	}
	now := db.NowMillis()
	_, err = s.store.Exec(ctx,
		`INSERT INTO portainer_connections (id, org_id, name, base_url, api_key_secret_id, allow_insecure_tls, status, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		connID, orgID, name, baseURL, secItem.ID, insecureInt, status, now,
	)
	if err != nil {
		return nil, err
	}
	return &types.PortainerConnection{
		ID:        connID,
		OrgID:     orgID,
		Name:      name,
		BaseURL:   baseURL,
		Status:    status,
		CreatedAt: now,
	}, nil
}

func (s *Service) ListConnections(ctx context.Context, orgID string) ([]types.PortainerConnection, error) {
	rows, err := s.store.Query(ctx,
		`SELECT id, org_id, name, base_url, status, created_at FROM portainer_connections WHERE org_id = ? ORDER BY created_at DESC`, orgID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []types.PortainerConnection
	for rows.Next() {
		var c types.PortainerConnection
		if err := rows.Scan(&c.ID, &c.OrgID, &c.Name, &c.BaseURL, &c.Status, &c.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Service) getConnCreds(ctx context.Context, orgID, connID string) (baseURL, apiKey string, allowInsecure bool, err error) {
	var secID string
	var insecureInt int
	err = s.store.QueryRow(ctx,
		`SELECT base_url, api_key_secret_id, allow_insecure_tls FROM portainer_connections WHERE id = ? AND org_id = ?`,
		connID, orgID,
	).Scan(&baseURL, &secID, &insecureInt)
	if err != nil {
		return "", "", false, fmt.Errorf("portainer connection not found: %w", err)
	}
	apiKey, err = s.vault.GetSecretDecrypted(ctx, secID)
	if err != nil {
		return "", "", false, fmt.Errorf("decrypt portainer api key: %w", err)
	}
	return baseURL, apiKey, insecureInt == 1, nil
}

// ListEndpoints proxies GET /api/endpoints from Portainer.io.
func (s *Service) ListEndpoints(ctx context.Context, orgID, connID string) ([]PortainerEndpoint, error) {
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return nil, err
	}
	raw, err := doPortainerReq(ctx, buildClient(insecure), baseURL, apiKey, http.MethodGet, "/api/endpoints", nil)
	if err != nil {
		return nil, err
	}
	var out []PortainerEndpoint
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListStacks proxies GET /api/stacks from Portainer.io.
func (s *Service) ListStacks(ctx context.Context, orgID, connID string) ([]PortainerStack, error) {
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return nil, err
	}
	raw, err := doPortainerReq(ctx, buildClient(insecure), baseURL, apiKey, http.MethodGet, "/api/stacks", nil)
	if err != nil {
		return nil, err
	}
	var out []PortainerStack
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// GetStackFile proxies GET /api/stacks/{id}/file from Portainer.io.
func (s *Service) GetStackFile(ctx context.Context, orgID, connID string, stackID int) (string, error) {
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return "", err
	}
	raw, err := doPortainerReq(ctx, buildClient(insecure), baseURL, apiKey, http.MethodGet, fmt.Sprintf("/api/stacks/%d/file", stackID), nil)
	if err != nil {
		return "", err
	}
	var res struct {
		StackFileContent string `json:"StackFileContent"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", err
	}
	return res.StackFileContent, nil
}

// ProxyDockerAction proxies container lifecycle commands (start/stop/restart) through Portainer Co-existence mode.
func (s *Service) ProxyDockerAction(ctx context.Context, orgID, connID string, endpointID int, containerID, action string) error {
	switch action {
	case "start", "stop", "restart":
	default:
		return fmt.Errorf("unsupported docker proxy action %q", action)
	}
	if strings.ContainsAny(containerID, "/\\\x00..") {
		return fmt.Errorf("invalid container id")
	}
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return err
	}
	path := fmt.Sprintf("/api/endpoints/%d/docker/containers/%s/%s", endpointID, containerID, action)
	_, err = doPortainerReq(ctx, buildClient(insecure), baseURL, apiKey, http.MethodPost, path, nil)
	return err
}

// ProxyDockerContainers lists containers via Portainer Docker Proxy API (/api/endpoints/{id}/docker/containers/json?all=1).
func (s *Service) ProxyDockerContainers(ctx context.Context, orgID, connID string, endpointID int) (json.RawMessage, error) {
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/api/endpoints/%d/docker/containers/json?all=1", endpointID)
	raw, err := doPortainerReq(ctx, buildClient(insecure), baseURL, apiKey, http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// AnalyzeMigrationReadiness executes Phase 2 Dry-Run Audit of a Portainer stack before File-First Takeover.
func (s *Service) AnalyzeMigrationReadiness(ctx context.Context, orgID, connID string, portainerStackID int) (*types.MigrationReport, error) {
	stacks, err := s.ListStacks(ctx, orgID, connID)
	if err != nil {
		return nil, err
	}
	var target *PortainerStack
	for i := range stacks {
		if stacks[i].ID == portainerStackID {
			target = &stacks[i]
			break
		}
	}
	if target == nil {
		return nil, fmt.Errorf("portainer stack %d not found", portainerStackID)
	}
	yamlContent, err := s.GetStackFile(ctx, orgID, connID, portainerStackID)
	if err != nil {
		return nil, err
	}

	report := &types.MigrationReport{
		PortainerStackID: target.ID,
		StackName:        target.Name,
		EndpointID:       target.EndpointID,
		IsSwarm:          target.Type == 1,
		Ready:            true,
		Score:            100,
		ComposeYAML:      yamlContent,
	}

	if target.Type == 1 {
		report.Ready = false
		report.Score -= 40
		report.Issues = append(report.Issues, types.MigrationIssue{
			Severity: "blocker",
			Code:     "SWARM_STACK",
			Message:  "Stack is deployed as Docker Swarm (Type=1); Standalone Compose File-First takeover requires Compose conversion.",
			Advice:   "Enable Optional Swarm Module or convert deploy.replicas to Standalone Compose.",
		})
	}
	if err := security.ValidateName("stack", target.Name); err != nil {
		report.Score -= 15
		report.Issues = append(report.Issues, types.MigrationIssue{
			Severity: "warning",
			Code:     "STACK_NAME_NORMALIZE",
			Message:  fmt.Sprintf("Stack name %q contains characters outside File-First allowlist and will be slugified.", target.Name),
			Advice:   "Confirm normalized slug in Guided Takeover step.",
		})
	}

	var doc map[string]any
	if err := yaml.Unmarshal([]byte(yamlContent), &doc); err != nil {
		report.Ready = false
		report.Score -= 50
		report.Issues = append(report.Issues, types.MigrationIssue{
			Severity: "blocker",
			Code:     "INVALID_YAML",
			Message:  fmt.Sprintf("Failed to parse Compose YAML: %v", err),
			Advice:   "Fix syntax errors before File-First takeover.",
		})
		return report, nil
	}

	if nets, ok := doc["networks"].(map[string]any); ok {
		for netName, raw := range nets {
			if nm, ok := raw.(map[string]any); ok {
				if ext, ok := nm["external"].(bool); ok && ext {
					report.ExternalNetworks = append(report.ExternalNetworks, netName)
					report.Score -= 5
					report.Issues = append(report.Issues, types.MigrationIssue{
						Severity: "info",
						Code:     "EXTERNAL_NETWORK",
						Message:  fmt.Sprintf("References external network %q; verify it exists on target Docker host.", netName),
						Advice:   "Ensure network exists before running compose up.",
					})
				}
			}
		}
	}

	if svcs, ok := doc["services"].(map[string]any); ok {
		for svcName, raw := range svcs {
			svc, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if vols, ok := svc["volumes"].([]any); ok {
				for _, v := range vols {
					src := ""
					if vs, ok := v.(string); ok {
						src, _, _ = strings.Cut(vs, ":")
					} else if vm, ok := v.(map[string]any); ok {
						src, _ = vm["source"].(string)
					}
					if strings.HasPrefix(src, "./") || strings.HasPrefix(src, "../") || src == "." {
						report.RelativeMounts = append(report.RelativeMounts, fmt.Sprintf("%s: %s", svcName, src))
						report.Score -= 15
						report.Issues = append(report.Issues, types.MigrationIssue{
							Severity: "warning",
							Code:     "RELATIVE_BIND_MOUNT",
							Message:  fmt.Sprintf("Service %q uses relative mount %q; Portainer compose-unpacker paths must be verified on host.", svcName, src),
							Advice:   "Convert to an absolute path or copy existing data into /opt/stacks/<project>/<stack>/.",
						})
					}
				}
			}
			if cn, ok := svc["container_name"].(string); ok && cn != "" {
				report.Score -= 5
				report.Issues = append(report.Issues, types.MigrationIssue{
					Severity: "info",
					Code:     "STATIC_CONTAINER_NAME",
					Message:  fmt.Sprintf("Service %q has container_name %q; zero-downtime parallel rollout requires removing container_name later.", svcName, cn),
					Advice:   "Existing container keeps running during takeover; update later for zero-downtime rollouts.",
				})
			}
		}
	}

	if report.Score < 0 {
		report.Score = 0
	}
	return report, nil
}

// TakeoverRequest configures Phase 3 Guided File-First Takeover without stopping running containers.
type TakeoverRequest struct {
	ConnectionID     string `json:"connection_id"`
	PortainerStackID int    `json:"portainer_stack_id"`
	TargetEnvID      string `json:"target_env_id"`
	TargetNodeID     string `json:"target_node_id"`
	ProjectSlug      string `json:"project_slug"`
	StackSlug        string `json:"stack_slug"`
}

// ExecuteFileFirstTakeover writes compose.yaml + .env to /opt/stacks/<project>/<stack>/ via Outbound Agent
// and records the stack in Compose Seaport DB WITHOUT stopping running containers.
func (s *Service) ExecuteFileFirstTakeover(ctx context.Context, orgID string, req TakeoverRequest, writer StackFileWriter) (*types.Stack, error) {
	if err := security.ValidateName("project", req.ProjectSlug); err != nil {
		return nil, err
	}
	if err := security.ValidateName("stack", req.StackSlug); err != nil {
		return nil, err
	}
	stacks, err := s.ListStacks(ctx, orgID, req.ConnectionID)
	if err != nil {
		return nil, err
	}
	var pStack *PortainerStack
	for i := range stacks {
		if stacks[i].ID == req.PortainerStackID {
			pStack = &stacks[i]
			break
		}
	}
	if pStack == nil {
		return nil, fmt.Errorf("portainer stack %d not found", req.PortainerStackID)
	}
	yamlContent, err := s.GetStackFile(ctx, orgID, req.ConnectionID, req.PortainerStackID)
	if err != nil {
		return nil, err
	}

	var envLines []string
	for _, ev := range pStack.Env {
		envLines = append(envLines, fmt.Sprintf("%s=%s", ev.Name, ev.Value))
	}
	dotEnv := strings.Join(envLines, "\n")
	if dotEnv != "" {
		dotEnv += "\n"
	}

	diskPath, err := writer.WriteStackFiles(ctx, req.TargetNodeID, req.ProjectSlug, req.StackSlug, types.StackFiles{
		ComposeFilename: "compose.yaml",
		ComposeYAML:     yamlContent,
		DotEnv:          dotEnv,
	})
	if err != nil {
		return nil, fmt.Errorf("write file-first stack on target node: %w", err)
	}

	status := "running"
	if pStack.Status == 2 {
		status = "stopped"
	}
	st := &types.Stack{
		ID:             db.NewID(),
		EnvID:          req.TargetEnvID,
		NodeID:         req.TargetNodeID,
		Name:           req.StackSlug,
		ProjectSlug:    req.ProjectSlug,
		DiskPath:       diskPath,
		ProxyDriver:    "caddy",
		Status:         status,
		AdoptedFromCLI: true,
	}
	if err := s.store.UpsertStack(ctx, st); err != nil {
		return nil, fmt.Errorf("save adopted stack: %w", err)
	}
	return st, nil
}

func buildClient(insecureTLS bool) *http.Client {
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: insecureTLS},
	}
	return &http.Client{Timeout: 10 * time.Second, Transport: tr}
}

func doPortainerReq(ctx context.Context, hc *http.Client, baseURL, apiKey, method, path string, body []byte) ([]byte, error) {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, baseURL+path, r)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-API-Key", apiKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("portainer %s %s returned HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(out)))
	}
	return out, nil
}

// ParseEndpointID parses a string endpoint ID safely.
func ParseEndpointID(raw string) (int, error) {
	return strconv.Atoi(raw)
}
