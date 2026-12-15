package bridge

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/vault"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
	"gopkg.in/yaml.v3"
)

// PortainerSnapshot summarizes live resource telemetry returned inside Portainer /api/endpoints.
type PortainerSnapshot struct {
	RunningContainerCount int    `json:"RunningContainerCount"`
	StoppedContainerCount int    `json:"StoppedContainerCount"`
	HealthyContainerCount int    `json:"HealthyContainerCount"`
	StackCount            int    `json:"StackCount"`
	ImageCount            int    `json:"ImageCount"`
	VolumeCount           int    `json:"VolumeCount"`
	TotalCPU              int    `json:"TotalCPU"`
	TotalMemory           int64  `json:"TotalMemory"`
	DockerVersion         string `json:"DockerVersion"`
	Swarm                 bool   `json:"Swarm"`
}

// PortainerKubernetesSnap summarizes Kubernetes telemetry returned inside Portainer /api/endpoints.
type PortainerKubernetesSnap struct {
	KubernetesVersion string `json:"KubernetesVersion"`
	NodeCount         int    `json:"NodeCount"`
	TotalCPU          int    `json:"TotalCPU"`
	TotalMemory       int64  `json:"TotalMemory"`
}

// PortainerEndpoint represents an Environment returned by Portainer /api/endpoints.
type PortainerEndpoint struct {
	ID         int                 `json:"Id"`
	Name       string              `json:"Name"`
	Type       int                 `json:"Type"` // 1=DockerLocal/API, 2=Agent, 3=ACI, 4=EdgeAgent, 5=K8s, 6=EdgeK8s, 7=EdgeAsync
	URL        string              `json:"URL"`
	PublicURL  string              `json:"PublicURL"`
	GroupID    int                 `json:"GroupId"`
	Status     int                 `json:"Status"` // 1=Up, 2=Down
	TagIDs     []int               `json:"TagIds"`
	Snapshots  []PortainerSnapshot `json:"Snapshots"`
	Kubernetes struct {
		Snapshots []PortainerKubernetesSnap `json:"Snapshots"`
	} `json:"Kubernetes"`
}

// PortainerGroup represents an Environment Group returned by Portainer /api/endpoint_groups.
type PortainerGroup struct {
	ID          int    `json:"Id"`
	Name        string `json:"Name"`
	Description string `json:"Description"`
	TagIDs      []int  `json:"TagIds"`
}

// PortainerTag represents a Tag returned by Portainer /api/tags (handles both ID and Id casing).
type PortainerTag struct {
	ID   int    `json:"ID"`
	Alt  int    `json:"Id"`
	Name string `json:"Name"`
}

func (t PortainerTag) EffectiveID() int {
	if t.ID != 0 {
		return t.ID
	}
	return t.Alt
}

// PortainerCreateEndpointReq configures registering a new Environment onto a linked Portainer.io server.
type PortainerCreateEndpointReq struct {
	Name                 string
	EndpointCreationType int // 1=DockerLocal/API, 2=Agent, 3=ACI, 4=Edge, 5=K8s
	URL                  string
	PublicURL            string
	GroupID              int
	TagIDs               []int
	TLS                  bool
	TLSSkipVerify        bool
	TLSSkipClientVerify  bool
}

// PortainerUpdateEndpointReq configures updating an Environment on a linked Portainer.io server.
type PortainerUpdateEndpointReq struct {
	Name      string `json:"Name,omitempty"`
	URL       string `json:"URL,omitempty"`
	PublicURL string `json:"PublicURL,omitempty"`
	GroupID   int    `json:"GroupID,omitempty"`
	TagIDs    []int  `json:"TagIds,omitempty"`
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
	if err := security.ValidateExternalURL(baseURL, s.allowPrivateURLs); err != nil {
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
	hc := s.httpClient(allowInsecureTLS)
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
	out := []types.PortainerConnection{}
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
	raw, err := doPortainerReq(ctx, s.httpClient(insecure), baseURL, apiKey, http.MethodGet, "/api/endpoints", nil)
	if err != nil {
		return nil, err
	}
	out := []PortainerEndpoint{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []PortainerEndpoint{}
	}
	return out, nil
}

// ListStacks proxies GET /api/stacks from Portainer.io.
func (s *Service) ListStacks(ctx context.Context, orgID, connID string) ([]PortainerStack, error) {
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return nil, err
	}
	raw, err := doPortainerReq(ctx, s.httpClient(insecure), baseURL, apiKey, http.MethodGet, "/api/stacks", nil)
	if err != nil {
		return nil, err
	}
	out := []PortainerStack{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []PortainerStack{}
	}
	return out, nil
}

// GetStackFile proxies GET /api/stacks/{id}/file from Portainer.io.
func (s *Service) GetStackFile(ctx context.Context, orgID, connID string, stackID int) (string, error) {
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return "", err
	}
	raw, err := doPortainerReq(ctx, s.httpClient(insecure), baseURL, apiKey, http.MethodGet, fmt.Sprintf("/api/stacks/%d/file", stackID), nil)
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

// ProxyDockerAction proxies container lifecycle commands (start/stop/restart/remove) through Portainer Co-existence mode.
func (s *Service) ProxyDockerAction(ctx context.Context, orgID, connID string, endpointID int, containerID, action string) error {
	if containerID == "" || strings.ContainsAny(containerID, "/\\\x00") || strings.Contains(containerID, "..") {
		return fmt.Errorf("invalid container id")
	}
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return err
	}
	switch action {
	case "start", "stop", "restart":
		path := fmt.Sprintf("/api/endpoints/%d/docker/containers/%s/%s", endpointID, containerID, action)
		_, err = doPortainerReq(ctx, s.httpClient(insecure), baseURL, apiKey, http.MethodPost, path, nil)
		return err
	case "remove":
		path := fmt.Sprintf("/api/endpoints/%d/docker/containers/%s?force=1", endpointID, containerID)
		_, err = doPortainerReq(ctx, s.httpClient(insecure), baseURL, apiKey, http.MethodDelete, path, nil)
		return err
	default:
		return fmt.Errorf("unsupported docker proxy action %q", action)
	}
}

// ListEndpointGroups proxies GET /api/endpoint_groups from Portainer.io.
func (s *Service) ListEndpointGroups(ctx context.Context, orgID, connID string) ([]PortainerGroup, error) {
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return nil, err
	}
	raw, err := doPortainerReq(ctx, s.httpClient(insecure), baseURL, apiKey, http.MethodGet, "/api/endpoint_groups", nil)
	if err != nil {
		return nil, err
	}
	out := []PortainerGroup{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = []PortainerGroup{}
	}
	return out, nil
}

// CreateEndpointGroup proxies POST /api/endpoint_groups on Portainer.io.
func (s *Service) CreateEndpointGroup(ctx context.Context, orgID, connID, name, description string) (*PortainerGroup, error) {
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return nil, err
	}
	body, _ := json.Marshal(map[string]any{
		"Name":        name,
		"Description": description,
	})
	raw, err := doPortainerReq(ctx, s.httpClient(insecure), baseURL, apiKey, http.MethodPost, "/api/endpoint_groups", body)
	if err != nil {
		return nil, err
	}
	var out PortainerGroup
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListTags proxies GET /api/tags from Portainer.io.
func (s *Service) ListTags(ctx context.Context, orgID, connID string) ([]PortainerTag, error) {
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return nil, err
	}
	raw, err := doPortainerReq(ctx, s.httpClient(insecure), baseURL, apiKey, http.MethodGet, "/api/tags", nil)
	if err != nil {
		return nil, err
	}
	var out []PortainerTag
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CreateTag proxies POST /api/tags on Portainer.io.
func (s *Service) CreateTag(ctx context.Context, orgID, connID, name string) (*PortainerTag, error) {
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return nil, err
	}
	body, _ := json.Marshal(map[string]any{"Name": name})
	raw, err := doPortainerReq(ctx, s.httpClient(insecure), baseURL, apiKey, http.MethodPost, "/api/tags", body)
	if err != nil {
		return nil, err
	}
	var out PortainerTag
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreatePortainerEndpoint registers a new endpoint onto Portainer.io via POST /api/endpoints (multipart/form-data).
func (s *Service) CreatePortainerEndpoint(ctx context.Context, orgID, connID string, pReq PortainerCreateEndpointReq) (*PortainerEndpoint, error) {
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("Name", pReq.Name)
	creationType := pReq.EndpointCreationType
	if creationType == 0 {
		creationType = 1
	}
	_ = mw.WriteField("EndpointCreationType", strconv.Itoa(creationType))
	if pReq.URL != "" {
		_ = mw.WriteField("URL", pReq.URL)
	}
	if pReq.PublicURL != "" {
		_ = mw.WriteField("PublicURL", pReq.PublicURL)
	}
	if pReq.GroupID > 0 {
		_ = mw.WriteField("GroupID", strconv.Itoa(pReq.GroupID))
	}
	if len(pReq.TagIDs) > 0 {
		b, _ := json.Marshal(pReq.TagIDs)
		_ = mw.WriteField("TagIds", string(b))
	}
	_ = mw.WriteField("TLS", strconv.FormatBool(pReq.TLS))
	_ = mw.WriteField("TLSSkipVerify", strconv.FormatBool(pReq.TLSSkipVerify))
	_ = mw.WriteField("TLSSkipClientVerify", strconv.FormatBool(pReq.TLSSkipClientVerify))
	_ = mw.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/endpoints", &buf)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-API-Key", apiKey)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := s.httpClient(insecure).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	outBytes, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("portainer POST /api/endpoints returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(outBytes)))
	}
	var ep PortainerEndpoint
	if err := json.Unmarshal(outBytes, &ep); err != nil {
		return nil, err
	}
	return &ep, nil
}

// UpdatePortainerEndpoint updates Name, URL, PublicURL, GroupID, and TagIds on Portainer.io.
func (s *Service) UpdatePortainerEndpoint(ctx context.Context, orgID, connID string, epID int, pReq PortainerUpdateEndpointReq) error {
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return err
	}
	body, _ := json.Marshal(pReq)
	_, err = doPortainerReq(ctx, s.httpClient(insecure), baseURL, apiKey, http.MethodPut, fmt.Sprintf("/api/endpoints/%d", epID), body)
	return err
}

// DeletePortainerEndpoint deletes an endpoint on Portainer.io.
func (s *Service) DeletePortainerEndpoint(ctx context.Context, orgID, connID string, epID int) error {
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return err
	}
	_, err = doPortainerReq(ctx, s.httpClient(insecure), baseURL, apiKey, http.MethodDelete, fmt.Sprintf("/api/endpoints/%d", epID), nil)
	return err
}

// ProxyDockerPing checks live Docker health/version through Portainer Docker Proxy.
func (s *Service) ProxyDockerPing(ctx context.Context, orgID, connID string, epID int) (string, error) {
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return "", err
	}
	hc := s.httpClient(insecure)
	raw, err := doPortainerReq(ctx, hc, baseURL, apiKey, http.MethodGet, fmt.Sprintf("/api/endpoints/%d/docker/version", epID), nil)
	if err != nil {
		if _, pErr := doPortainerReq(ctx, hc, baseURL, apiKey, http.MethodGet, fmt.Sprintf("/api/endpoints/%d/docker/_ping", epID), nil); pErr != nil {
			return "", err
		}
		return "ok", nil
	}
	var ver struct {
		Version    string `json:"Version"`
		APIVersion string `json:"ApiVersion"`
	}
	_ = json.Unmarshal(raw, &ver)
	if ver.Version != "" {
		return ver.Version, nil
	}
	if ver.APIVersion != "" {
		return ver.APIVersion, nil
	}
	return "ok", nil
}

// ProxyDockerContainersSummary returns typed ContainerSummary items from Portainer Docker Proxy.
func (s *Service) ProxyDockerContainersSummary(ctx context.Context, orgID, connID string, epID int) ([]types.ContainerSummary, error) {
	raw, err := s.ProxyDockerContainers(ctx, orgID, connID, epID)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		ID      string            `json:"Id"`
		Names   []string          `json:"Names"`
		Image   string            `json:"Image"`
		State   string            `json:"State"`
		Status  string            `json:"Status"`
		Created int64             `json:"Created"`
		Labels  map[string]string `json:"Labels"`
		Ports   []struct {
			IP          string `json:"IP"`
			PrivatePort uint16 `json:"PrivatePort"`
			PublicPort  uint16 `json:"PublicPort"`
			Type        string `json:"Type"`
		} `json:"Ports"`
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, err
	}
	out := make([]types.ContainerSummary, 0, len(rows))
	for _, r := range rows {
		ports := make([]types.PortBinding, 0, len(r.Ports))
		for _, p := range r.Ports {
			ports = append(ports, types.PortBinding{
				IP:          p.IP,
				PrivatePort: p.PrivatePort,
				PublicPort:  p.PublicPort,
				Type:        p.Type,
			})
		}
		out = append(out, types.ContainerSummary{
			ID:         r.ID,
			Names:      r.Names,
			Image:      r.Image,
			State:      r.State,
			Status:     r.Status,
			Created:    r.Created,
			Labels:     r.Labels,
			Ports:      ports,
			StackName:  r.Labels["com.docker.compose.project"],
			WorkingDir: r.Labels["com.docker.compose.project.working_dir"],
		})
	}
	return out, nil
}

// ProxyDockerContainerLogs fetches container stdout/stderr logs from Portainer Docker Proxy.
func (s *Service) ProxyDockerContainerLogs(ctx context.Context, orgID, connID string, epID int, containerID, tail string) (string, error) {
	if containerID == "" || strings.ContainsAny(containerID, "/\\\x00") || strings.Contains(containerID, "..") {
		return "", fmt.Errorf("invalid container id")
	}
	if tail == "" {
		tail = "200"
	}
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return "", err
	}
	path := fmt.Sprintf("/api/endpoints/%d/docker/containers/%s/logs?stdout=1&stderr=1&timestamps=1&tail=%s", epID, containerID, url.QueryEscape(tail))
	raw, err := doPortainerReq(ctx, s.httpClient(insecure), baseURL, apiKey, http.MethodGet, path, nil)
	if err != nil {
		return "", err
	}
	return stripDockerMuxHeaders(raw), nil
}

func stripDockerMuxHeaders(raw []byte) string {
	// Strip 8-byte Docker multiplexed stream headers if present, fallback to raw text.
	if len(raw) < 8 || (raw[0] != 1 && raw[0] != 2 && raw[0] != 0) || raw[1] != 0 || raw[2] != 0 || raw[3] != 0 {
		return string(raw)
	}
	var out strings.Builder
	i := 0
	for i+8 <= len(raw) {
		stream := raw[i]
		if (stream != 0 && stream != 1 && stream != 2) || raw[i+1] != 0 || raw[i+2] != 0 || raw[i+3] != 0 {
			return string(raw)
		}
		sz := int(raw[i+4])<<24 | int(raw[i+5])<<16 | int(raw[i+6])<<8 | int(raw[i+7])
		i += 8
		if sz < 0 || i+sz > len(raw) {
			break
		}
		out.Write(raw[i : i+sz])
		i += sz
	}
	if out.Len() == 0 {
		return string(raw)
	}
	return out.String()
}

// ProxyDockerImagesSummary lists Docker images via Portainer Docker Proxy.
func (s *Service) ProxyDockerImagesSummary(ctx context.Context, orgID, connID string, epID int) ([]types.ImageSummary, error) {
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return nil, err
	}
	raw, err := doPortainerReq(ctx, s.httpClient(insecure), baseURL, apiKey, http.MethodGet, fmt.Sprintf("/api/endpoints/%d/docker/images/json", epID), nil)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		ID       string   `json:"Id"`
		RepoTags []string `json:"RepoTags"`
		Size     int64    `json:"Size"`
		Created  int64    `json:"Created"`
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, err
	}
	out := make([]types.ImageSummary, 0, len(rows))
	for _, r := range rows {
		out = append(out, types.ImageSummary{ID: r.ID, RepoTags: r.RepoTags, Size: r.Size, Created: r.Created})
	}
	return out, nil
}

// ProxyDockerPullImage pulls an image via Portainer Docker Proxy.
func (s *Service) ProxyDockerPullImage(ctx context.Context, orgID, connID string, epID int, imageRef string) error {
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return err
	}
	path := fmt.Sprintf("/api/endpoints/%d/docker/images/create?fromImage=%s", epID, url.QueryEscape(imageRef))
	_, err = doPortainerReq(ctx, s.httpClient(insecure), baseURL, apiKey, http.MethodPost, path, nil)
	return err
}

// ProxyDockerRemoveImage removes an image via Portainer Docker Proxy.
func (s *Service) ProxyDockerRemoveImage(ctx context.Context, orgID, connID string, epID int, imageID string) error {
	if strings.ContainsAny(imageID, "\\\x00") || imageID == "" {
		return fmt.Errorf("invalid image id")
	}
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return err
	}
	path := fmt.Sprintf("/api/endpoints/%d/docker/images/%s?force=1", epID, url.PathEscape(imageID))
	_, err = doPortainerReq(ctx, s.httpClient(insecure), baseURL, apiKey, http.MethodDelete, path, nil)
	return err
}

// ProxyDockerVolumesSummary lists Docker volumes via Portainer Docker Proxy.
func (s *Service) ProxyDockerVolumesSummary(ctx context.Context, orgID, connID string, epID int) ([]types.VolumeSummary, error) {
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return nil, err
	}
	raw, err := doPortainerReq(ctx, s.httpClient(insecure), baseURL, apiKey, http.MethodGet, fmt.Sprintf("/api/endpoints/%d/docker/volumes", epID), nil)
	if err != nil {
		return nil, err
	}
	var res struct {
		Volumes []struct {
			Name       string            `json:"Name"`
			Driver     string            `json:"Driver"`
			Mountpoint string            `json:"Mountpoint"`
			Labels     map[string]string `json:"Labels"`
			Scope      string            `json:"Scope"`
		} `json:"Volumes"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	out := make([]types.VolumeSummary, 0, len(res.Volumes))
	for _, v := range res.Volumes {
		out = append(out, types.VolumeSummary{Name: v.Name, Driver: v.Driver, Mountpoint: v.Mountpoint, Labels: v.Labels, Scope: v.Scope})
	}
	return out, nil
}

// ProxyDockerCreateVolume creates a volume via Portainer Docker Proxy.
func (s *Service) ProxyDockerCreateVolume(ctx context.Context, orgID, connID string, epID int, name, driver string) (types.VolumeSummary, error) {
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return types.VolumeSummary{}, err
	}
	body, _ := json.Marshal(map[string]any{"Name": name, "Driver": driver})
	raw, err := doPortainerReq(ctx, s.httpClient(insecure), baseURL, apiKey, http.MethodPost, fmt.Sprintf("/api/endpoints/%d/docker/volumes/create", epID), body)
	if err != nil {
		return types.VolumeSummary{}, err
	}
	var v struct {
		Name       string            `json:"Name"`
		Driver     string            `json:"Driver"`
		Mountpoint string            `json:"Mountpoint"`
		Labels     map[string]string `json:"Labels"`
		Scope      string            `json:"Scope"`
	}
	_ = json.Unmarshal(raw, &v)
	return types.VolumeSummary{Name: v.Name, Driver: v.Driver, Mountpoint: v.Mountpoint, Labels: v.Labels, Scope: v.Scope}, nil
}

// ProxyDockerRemoveVolume deletes a volume via Portainer Docker Proxy.
func (s *Service) ProxyDockerRemoveVolume(ctx context.Context, orgID, connID string, epID int, name string) error {
	if strings.ContainsAny(name, "/\\\x00") || name == "" {
		return fmt.Errorf("invalid volume name")
	}
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return err
	}
	_, err = doPortainerReq(ctx, s.httpClient(insecure), baseURL, apiKey, http.MethodDelete, fmt.Sprintf("/api/endpoints/%d/docker/volumes/%s", epID, url.PathEscape(name)), nil)
	return err
}

// ProxyDockerNetworksSummary lists Docker networks via Portainer Docker Proxy.
func (s *Service) ProxyDockerNetworksSummary(ctx context.Context, orgID, connID string, epID int) ([]types.NetworkSummary, error) {
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return nil, err
	}
	raw, err := doPortainerReq(ctx, s.httpClient(insecure), baseURL, apiKey, http.MethodGet, fmt.Sprintf("/api/endpoints/%d/docker/networks", epID), nil)
	if err != nil {
		return nil, err
	}
	var rows []struct {
		ID       string            `json:"Id"`
		Name     string            `json:"Name"`
		Driver   string            `json:"Driver"`
		Scope    string            `json:"Scope"`
		Internal bool              `json:"Internal"`
		Labels   map[string]string `json:"Labels"`
	}
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, err
	}
	out := make([]types.NetworkSummary, 0, len(rows))
	for _, n := range rows {
		out = append(out, types.NetworkSummary{ID: n.ID, Name: n.Name, Driver: n.Driver, Scope: n.Scope, Internal: n.Internal, Labels: n.Labels})
	}
	return out, nil
}

// ProxyDockerCreateNetwork creates a Docker network via Portainer Docker Proxy.
func (s *Service) ProxyDockerCreateNetwork(ctx context.Context, orgID, connID string, epID int, name, driver string, internal bool) (string, error) {
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return "", err
	}
	if driver == "" {
		driver = "bridge"
	}
	body, _ := json.Marshal(map[string]any{"Name": name, "Driver": driver, "Internal": internal})
	raw, err := doPortainerReq(ctx, s.httpClient(insecure), baseURL, apiKey, http.MethodPost, fmt.Sprintf("/api/endpoints/%d/docker/networks/create", epID), body)
	if err != nil {
		return "", err
	}
	var res struct {
		ID string `json:"Id"`
	}
	_ = json.Unmarshal(raw, &res)
	return res.ID, nil
}

// ProxyDockerRemoveNetwork deletes a Docker network via Portainer Docker Proxy.
func (s *Service) ProxyDockerRemoveNetwork(ctx context.Context, orgID, connID string, epID int, netID string) error {
	if strings.ContainsAny(netID, "/\\\x00") || netID == "" {
		return fmt.Errorf("invalid network id")
	}
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return err
	}
	_, err = doPortainerReq(ctx, s.httpClient(insecure), baseURL, apiKey, http.MethodDelete, fmt.Sprintf("/api/endpoints/%d/docker/networks/%s", epID, url.PathEscape(netID)), nil)
	return err
}

// ProxyDockerInspectContainer inspects a container via Portainer Docker Proxy.
func (s *Service) ProxyDockerInspectContainer(ctx context.Context, orgID, connID string, epID int, containerID string) (any, error) {
	if containerID == "" || strings.ContainsAny(containerID, "/\\\x00") || strings.Contains(containerID, "..") {
		return nil, fmt.Errorf("invalid container id")
	}
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return nil, err
	}
	raw, err := doPortainerReq(ctx, s.httpClient(insecure), baseURL, apiKey, http.MethodGet, fmt.Sprintf("/api/endpoints/%d/docker/containers/%s/json", epID, url.PathEscape(containerID)), nil)
	if err != nil {
		return nil, err
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ProxyDockerContainerStats fetches one-shot container stats via Portainer Docker Proxy.
func (s *Service) ProxyDockerContainerStats(ctx context.Context, orgID, connID string, epID int, containerID string) (map[string]any, error) {
	if containerID == "" || strings.ContainsAny(containerID, "/\\\x00") || strings.Contains(containerID, "..") {
		return nil, fmt.Errorf("invalid container id")
	}
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return nil, err
	}
	raw, err := doPortainerReq(ctx, s.httpClient(insecure), baseURL, apiKey, http.MethodGet, fmt.Sprintf("/api/endpoints/%d/docker/containers/%s/stats?stream=false", epID, url.PathEscape(containerID)), nil)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ProxyDockerPrune runs Docker prune on containers, images, volumes, or networks via Portainer Docker Proxy.
func (s *Service) ProxyDockerPrune(ctx context.Context, orgID, connID string, epID int, kind string) (map[string]any, error) {
	switch kind {
	case "containers", "images", "volumes", "networks":
	default:
		return nil, fmt.Errorf("unsupported prune kind %q", kind)
	}
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return nil, err
	}
	raw, err := doPortainerReq(ctx, s.httpClient(insecure), baseURL, apiKey, http.MethodPost, fmt.Sprintf("/api/endpoints/%d/docker/%s/prune", epID, kind), nil)
	if err != nil {
		return nil, err
	}
	var rep map[string]any
	_ = json.Unmarshal(raw, &rep)
	deletedCount := 0
	for _, key := range []string{"ContainersDeleted", "ImagesDeleted", "VolumesDeleted", "NetworksDeleted"} {
		if arr, ok := rep[key].([]any); ok {
			deletedCount += len(arr)
		}
	}
	var spaceReclaimed int64
	if sr, ok := rep["SpaceReclaimed"].(float64); ok {
		spaceReclaimed = int64(sr)
	}
	return map[string]any{
		"kind":            kind,
		"deleted_count":   deletedCount,
		"space_reclaimed": spaceReclaimed,
		"report":          rep,
	}, nil
}

// ProxyKubernetesNamespaces lists Kubernetes namespaces via Portainer Kubernetes Proxy.
func (s *Service) ProxyKubernetesNamespaces(ctx context.Context, orgID, connID string, epID int) ([]types.K8sNamespaceSummary, error) {
	raw, err := s.ProxyKubernetesRequest(ctx, orgID, connID, epID, http.MethodGet, "/api/v1/namespaces", nil)
	if err != nil {
		return nil, err
	}
	var res struct {
		Items []struct {
			Metadata struct {
				Name              string `json:"name"`
				CreationTimestamp string `json:"creationTimestamp"`
			} `json:"metadata"`
			Status struct {
				Phase string `json:"phase"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	out := make([]types.K8sNamespaceSummary, 0, len(res.Items))
	for _, it := range res.Items {
		out = append(out, types.K8sNamespaceSummary{
			Name:      it.Metadata.Name,
			Status:    it.Status.Phase,
			CreatedAt: it.Metadata.CreationTimestamp,
		})
	}
	return out, nil
}

// ProxyKubernetesRequest forwards a Kubernetes API request through Portainer (/api/endpoints/{id}/kubernetes/...).
func (s *Service) ProxyKubernetesRequest(ctx context.Context, orgID, connID string, epID int, method, k8sPath string, body []byte) ([]byte, error) {
	return s.ProxyKubernetesRequestWithContentType(ctx, orgID, connID, epID, method, k8sPath, "application/json", body)
}

// ProxyKubernetesRequestWithContentType forwards a Kubernetes API request through Portainer with an explicit Content-Type.
func (s *Service) ProxyKubernetesRequestWithContentType(ctx context.Context, orgID, connID string, epID int, method, k8sPath, contentType string, body []byte) ([]byte, error) {
	if !strings.HasPrefix(k8sPath, "/") || strings.Contains(k8sPath, "..") || strings.ContainsAny(k8sPath, "\\\x00") {
		return nil, fmt.Errorf("invalid kubernetes path %q", k8sPath)
	}
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return nil, err
	}
	return doPortainerReqWithContentType(ctx, s.httpClient(insecure), baseURL, apiKey, method, fmt.Sprintf("/api/endpoints/%d/kubernetes%s", epID, k8sPath), contentType, body)
}

// ProxyDockerContainers lists containers via Portainer Docker Proxy API (/api/endpoints/{id}/docker/containers/json?all=1).
func (s *Service) ProxyDockerContainers(ctx context.Context, orgID, connID string, endpointID int) (json.RawMessage, error) {
	baseURL, apiKey, insecure, err := s.getConnCreds(ctx, orgID, connID)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/api/endpoints/%d/docker/containers/json?all=1", endpointID)
	raw, err := doPortainerReq(ctx, s.httpClient(insecure), baseURL, apiKey, http.MethodGet, path, nil)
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
		Issues:           []types.MigrationIssue{},
		RelativeMounts:   []string{},
		ExternalNetworks: []string{},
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

func (s *Service) httpClient(insecureTLS bool) *http.Client {
	tr := &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: insecureTLS},
	}
	allowPriv := s.allowPrivateURLs
	return &http.Client{
		Timeout:   10 * time.Second,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return fmt.Errorf("stopped after 5 redirects")
			}
			return security.ValidateExternalURL(req.URL.String(), allowPriv)
		},
	}
}

func doPortainerReq(ctx context.Context, hc *http.Client, baseURL, apiKey, method, path string, body []byte) ([]byte, error) {
	return doPortainerReqWithContentType(ctx, hc, baseURL, apiKey, method, path, "application/json", body)
}

func doPortainerReqWithContentType(ctx context.Context, hc *http.Client, baseURL, apiKey, method, path, contentType string, body []byte) ([]byte, error) {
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
		if strings.TrimSpace(contentType) == "" {
			contentType = "application/json"
		}
		req.Header.Set("Content-Type", contentType)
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
