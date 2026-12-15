package endpoints_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/auth"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/bridge"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/config"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/endpoints"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/tunnel"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/vault"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

func setupTestEnv(t *testing.T) (*endpoints.Service, *db.DB, *auth.RBAC, *vault.Vault, *bridge.Service, string) {
	svc, store, rbac, v, br, _, orgID := setupTestEnvWithHub(t)
	return svc, store, rbac, v, br, orgID
}

func setupTestEnvWithHub(t *testing.T) (*endpoints.Service, *db.DB, *auth.RBAC, *vault.Vault, *bridge.Service, *tunnel.Hub, string) {
	t.Helper()
	ctx := context.Background()
	tmp := t.TempDir()
	kek := make([]byte, 32)
	_, _ = rand.Read(kek)
	jwtSec := make([]byte, 32)
	_, _ = rand.Read(jwtSec)

	cfg := &config.Config{
		Env:              "development",
		DBDriver:         "sqlite",
		DBDSN:            filepath.Join(tmp, "test.db"),
		DataDir:          tmp,
		StacksDir:        filepath.Join(tmp, "stacks"),
		MasterKEK:        kek,
		KEKConfigured:    true,
		JWTSecret:        jwtSec,
		PublicURL:        "https://seaport.local:8080",
		TunnelAddr:       "seaport.local:8443",
		AllowPrivateURLs: true,
	}
	store, err := db.Open(ctx, "sqlite", cfg.DBDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	authSvc, err := auth.NewService(store, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := authSvc.BootstrapAdminFromEnv(ctx); err != nil {
		t.Fatal(err)
	}
	o := &types.Organization{Name: "KingPac Ops", Slug: "kingpac"}
	if err := store.CreateOrganization(ctx, o); err != nil {
		t.Fatal(err)
	}
	v, _ := vault.NewVault(store, kek, security.NewSecretRedactor())
	ca, _ := tunnel.LoadOrCreateCA(tmp)
	hub := tunnel.NewHub(store, ca)
	br := bridge.NewService(store, v, true)
	svc := endpoints.NewService(store, v, hub, br, nil, cfg)
	return svc, store, authSvc.RBAC, v, br, hub, o.ID
}

func TestDefaultsGroupsTagsWizardAndManageAccess(t *testing.T) {
	ctx := context.Background()
	svc, store, rbac, _, _, orgID := setupTestEnv(t)

	groups, err := svc.ListGroups(ctx, orgID)
	if err != nil {
		t.Fatal(err)
	}
	if len(groups) < 4 {
		t.Fatalf("expected 4 default groups (Unassigned, Production, UAT, DevOps), got %d", len(groups))
	}

	// Default local endpoint should be seeded
	eps, err := svc.ListEndpoints(ctx, endpoints.ListFilter{OrgID: orgID})
	if err != nil || len(eps) != 1 || eps[0].Name != "local" {
		t.Fatalf("expected default local endpoint, got %+v (err=%v)", eps, err)
	}

	// Create Tag + Custom Group
	tag, err := svc.CreateTag(ctx, orgID, "gpu-node")
	if err != nil || tag.Name != "gpu-node" {
		t.Fatalf("create tag failed: %v", err)
	}
	grp, err := svc.CreateGroup(ctx, orgID, "Staging", "Pre-prod hosts", []string{"gpu-node"})
	if err != nil || grp.Name != "Staging" {
		t.Fatalf("create group failed: %v", err)
	}

	// Create Outbound Seaport Agent endpoint via Wizard + TLS Vault encryption test
	res, err := svc.CreateEndpoint(ctx, endpoints.CreateEndpointRequest{
		OrgID:       orgID,
		Name:        "docker-prod01",
		EnvType:     "docker_standalone",
		ConnectMode: "seaport_agent",
		GroupID:     grp.ID,
		Tags:        []string{"gpu-node", "ap-southeast-1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Commands.JoinToken == "" || !strings.Contains(res.Commands.LinuxWSL, "seaport-agent") {
		t.Fatalf("expected join token & install command, got %+v", res.Commands)
	}
	if res.Endpoint.GroupName != "Staging" || len(res.Endpoint.Tags) != 2 {
		t.Fatalf("unexpected endpoint metadata: %+v", res.Endpoint)
	}

	// Portainer Agent :9001 Wizard command generation parity
	pCmds := svc.BuildWizardCommands("docker_standalone", "portainer_agent", "node-02", "tcp://10.0.0.10:9001", "")
	if !strings.Contains(pCmds.LinuxWSL, "portainer/agent") || !strings.Contains(pCmds.WindowsWCS, "9001:9001") {
		t.Fatalf("unexpected portainer agent wizard commands: %+v", pCmds)
	}

	// Per-endpoint Manage Access RBAC check (CWE-639 guard)
	viewer := &db.User{Email: "viewer@kingpac.local", DisplayName: "Viewer", PasswordHash: "x"}
	op := &db.User{Email: "op@kingpac.local", DisplayName: "Operator", PasswordHash: "x"}
	_ = store.CreateUser(ctx, viewer)
	_ = store.CreateUser(ctx, op)
	_ = store.UpsertRoleBinding(ctx, &db.RoleBinding{UserID: viewer.ID, OrgID: orgID, ProjectID: "*", EnvID: "*", Role: "viewer"})
	_ = store.UpsertRoleBinding(ctx, &db.RoleBinding{UserID: op.ID, OrgID: orgID, ProjectID: "*", EnvID: "*", Role: "developer"})
	_ = rbac.Reload(ctx)

	if _, err := svc.SetAccess(ctx, res.Endpoint.ID, []endpoints.AccessEntryInput{
		{UserID: op.ID, Role: "operator"},
	}); err != nil {
		t.Fatal(err)
	}

	viewerClaims := &auth.Claims{UserID: viewer.ID, Email: viewer.Email}
	opClaims := &auth.Claims{UserID: op.ID, Email: op.Email}

	if _, allowed, _ := svc.AuthorizeEndpoint(ctx, viewerClaims, rbac, res.Endpoint.ID, "read"); allowed {
		t.Fatalf("restricted endpoint MUST deny unassigned viewer")
	}
	if _, allowed, _ := svc.AuthorizeEndpoint(ctx, opClaims, rbac, res.Endpoint.ID, "operate"); !allowed {
		t.Fatalf("restricted endpoint MUST allow assigned operator")
	}
	if _, allowed, _ := svc.AuthorizeEndpoint(ctx, opClaims, rbac, res.Endpoint.ID, "admin"); allowed {
		t.Fatalf("operator role MUST NOT allow admin actions")
	}
}

func TestTwoWayPortainerSyncAndLiveProxy(t *testing.T) {
	ctx := context.Background()
	svc, _, _, _, br, orgID := setupTestEnv(t)

	var mu sync.Mutex
	portainerEp1Name := "adm-docker-prod"
	restartedCID := ""
	createdOnPortainer := ""
	deletedRemoteID := ""

	mockPortainer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "ptr_secret_key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/endpoint_groups":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"Id": 1, "Name": "Unassigned", "Description": ""},
				{"Id": 2, "Name": "Production", "Description": "Prod"},
				{"Id": 3, "Name": "UAT", "Description": "UAT"},
				{"Id": 4, "Name": "DevOps", "Description": "DevOps"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/tags":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"ID": 10, "Name": "lakehouse"},
				{"ID": 11, "Name": "k8s"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/tags":
			_ = json.NewEncoder(w).Encode(map[string]any{"ID": 12, "Name": "custom"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/endpoints":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"Id": 1, "Name": portainerEp1Name, "Type": 2, "URL": "tcp://192.168.1.80:9001", "GroupId": 2, "Status": 1, "TagIds": []int{10},
					"Snapshots": []map[string]any{{"RunningContainerCount": 8, "StoppedContainerCount": 1, "StackCount": 3, "ImageCount": 12, "VolumeCount": 5, "TotalCPU": 8, "TotalMemory": 17179869184, "DockerVersion": "27.4.0"}},
				},
				{
					"Id": 2, "Name": "k8s-cluster", "Type": 5, "URL": "192.168.1.92:30778", "GroupId": 4, "Status": 1, "TagIds": []int{11},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/endpoints":
			createdOnPortainer = r.FormValue("Name")
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": 99, "Name": createdOnPortainer, "Type": 2, "URL": r.FormValue("URL"), "GroupId": 2, "Status": 1})
		case r.Method == http.MethodPut && r.URL.Path == "/api/endpoints/1":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if n, ok := body["Name"].(string); ok && n != "" {
				portainerEp1Name = n
			}
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/endpoints/"):
			deletedRemoteID = strings.TrimPrefix(r.URL.Path, "/api/endpoints/")
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/api/endpoints/1/docker/containers/json":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"Id": "ctr_111", "Names": []string{"/api-gateway"}, "Image": "nginx:1.27", "State": "running", "Status": "Up 2 hours"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/endpoints/1/docker/containers/ctr_111/restart":
			restartedCID = "ctr_111"
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodGet && r.URL.Path == "/api/endpoints/2/kubernetes/api/v1/namespaces":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{"metadata": map[string]any{"name": "default"}, "status": map[string]any{"phase": "Active"}},
					{"metadata": map[string]any{"name": "seaport-prod"}, "status": map[string]any{"phase": "Active"}},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockPortainer.Close()

	// Link mock Portainer
	conn, err := br.Connect(ctx, orgID, "KPI Portainer", mockPortainer.URL, "ptr_secret_key", true)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Sync Environments, Groups & Tags from Portainer
	sum, err := svc.SyncFromPortainer(ctx, orgID, conn.ID)
	if err != nil {
		t.Fatal(err)
	}
	if sum.EndpointsSynced != 2 || sum.GroupsSynced != 4 || sum.TagsSynced != 2 {
		t.Fatalf("unexpected sync summary: %+v", sum)
	}

	// Re-sync must be idempotent (still 1 local + 2 portainer = 3)
	if _, err := svc.SyncFromPortainer(ctx, orgID, conn.ID); err != nil {
		t.Fatal(err)
	}
	eps, err := svc.ListEndpoints(ctx, endpoints.ListFilter{OrgID: orgID, Source: "portainer"})
	if err != nil || len(eps) != 2 {
		t.Fatalf("expected 2 synced portainer endpoints, got %d (err=%v)", len(eps), err)
	}

	var dockerEp, k8sEp *types.Endpoint
	for i := range eps {
		if eps[i].Name == "adm-docker-prod" {
			dockerEp = &eps[i]
		} else if eps[i].Name == "k8s-cluster" {
			k8sEp = &eps[i]
		}
	}
	if dockerEp == nil || k8sEp == nil {
		t.Fatalf("missing synced endpoints: %+v", eps)
	}
	if dockerEp.GroupName != "Production" || dockerEp.Snapshot.RunningContainers != 8 {
		t.Fatalf("expected Production group & snapshot=8, got %+v", dockerEp)
	}

	// 2. Live Docker Proxy on Portainer Environment
	ctrs, err := svc.ListContainers(ctx, dockerEp)
	if err != nil || len(ctrs) != 1 || ctrs[0].Image != "nginx:1.27" {
		t.Fatalf("unexpected portainer proxied containers: %+v (err=%v)", ctrs, err)
	}
	if err := svc.ContainerAction(ctx, dockerEp, "ctr_111", "restart"); err != nil {
		t.Fatal(err)
	}
	if restartedCID != "ctr_111" {
		t.Fatalf("expected restart proxied to ctr_111")
	}

	// 3. Live Kubernetes Namespaces Proxy on Portainer K8s Environment
	nss, err := svc.ListK8sNamespaces(ctx, k8sEp)
	if err != nil || len(nss) != 2 || nss[1].Name != "seaport-prod" {
		t.Fatalf("unexpected k8s namespaces: %+v (err=%v)", nss, err)
	}

	// 4. Two-Way Update & Create/Delete onto Portainer
	syncBack := true
	updated, err := svc.UpdateEndpoint(ctx, orgID, dockerEp.ID, endpoints.UpdateEndpointRequest{
		Name:            "adm-docker-prod-v2",
		SyncToPortainer: &syncBack,
	})
	if err != nil || updated.Name != "adm-docker-prod-v2" || portainerEp1Name != "adm-docker-prod-v2" {
		t.Fatalf("two-way update failed: %+v / remote=%s (err=%v)", updated, portainerEp1Name, err)
	}

	createdRes, err := svc.CreateEndpoint(ctx, endpoints.CreateEndpointRequest{
		OrgID:                     orgID,
		Name:                      "docker-uat02",
		EnvType:                   "docker_standalone",
		ConnectMode:               "portainer_agent",
		URL:                       "tcp://192.168.10.55:9001",
		GroupName:                 "Production",
		RegisterOnPortainerConnID: conn.ID,
	})
	if err != nil || createdOnPortainer != "docker-uat02" || createdRes.Endpoint.PortainerEndpointID != 99 {
		t.Fatalf("two-way create on portainer failed: %+v (err=%v)", createdRes, err)
	}

	if err := svc.DeleteEndpoint(ctx, orgID, createdRes.Endpoint.ID, true); err != nil || deletedRemoteID != "99" {
		t.Fatalf("two-way delete failed: remote=%s (err=%v)", deletedRemoteID, err)
	}
}

func TestExtractDiscoveredStacksAndSyntheticYAML(t *testing.T) {
	ctrs := []types.ContainerSummary{
		{
			ID:     "c1",
			Names:  []string{"/web-api-1"},
			Image:  "nginx:1.27",
			State:  "running",
			Ports:  []types.PortBinding{{PublicPort: 8080, PrivatePort: 80, Type: "tcp"}},
			Labels: map[string]string{"com.docker.compose.project": "web-stack", "com.docker.compose.service": "api", "com.docker.compose.project.working_dir": "/srv/web"},
		},
		{
			ID:     "c2",
			Names:  []string{"/web-db-1"},
			Image:  "postgres:16",
			State:  "exited",
			Labels: map[string]string{"com.docker.compose.project": "web-stack", "com.docker.compose.service": "db"},
		},
		{
			ID:     "c3",
			Names:  []string{"/swarm_worker.1"},
			Image:  "redis:7",
			State:  "running",
			Labels: map[string]string{"com.docker.stack.namespace": "monitoring"},
		},
	}

	discovered := endpoints.ExtractDiscoveredStacks(ctrs, "ep-1")
	if len(discovered) != 2 {
		t.Fatalf("expected 2 discovered stacks (monitoring, web-stack), got %d: %+v", len(discovered), discovered)
	}
	if discovered[0].Name != "monitoring" || discovered[0].Source != "docker_swarm" || discovered[0].Status != "running" {
		t.Fatalf("unexpected first stack: %+v", discovered[0])
	}
	if discovered[1].Name != "web-stack" || discovered[1].Status != "partial" || discovered[1].ContainerCount != 2 || discovered[1].RunningCount != 1 {
		t.Fatalf("unexpected second stack: %+v", discovered[1])
	}

	yamlOut := endpoints.BuildSyntheticComposeYAML("web-stack", ctrs)
	if !strings.Contains(yamlOut, "nginx:1.27") || !strings.Contains(yamlOut, "8080:80") || !strings.Contains(yamlOut, "postgres:16") {
		t.Fatalf("synthetic compose YAML missing expected services/ports:\n%s", yamlOut)
	}
}

func TestListTagsNoDeadlockSocketGuardAndJoinTokenLink(t *testing.T) {
	ctx := context.Background()
	svc, _, _, _, _, hub, orgID := setupTestEnvWithHub(t)

	// 1. Socket creation must be rejected when EnforceSocketAdmin=true and IsSuperAdmin=false
	if _, err := svc.CreateEndpoint(ctx, endpoints.CreateEndpointRequest{
		OrgID:              orgID,
		Name:               "blocked-sock",
		EnvType:            "docker_standalone",
		ConnectMode:        "socket",
		URL:                "unix:///var/run/docker.sock",
		IsSuperAdmin:       false,
		EnforceSocketAdmin: true,
	}); err == nil {
		t.Fatalf("expected non-superadmin docker_socket endpoint creation to be blocked")
	}

	// 2. Preview join_token reuse + EnrollAgent links NodeID onto Endpoint
	tok, err := hub.CreateJoinToken(ctx, orgID, "edge-node-01", "runtime", "")
	if err != nil {
		t.Fatalf("CreateJoinToken failed: %v", err)
	}
	epRes, err := svc.CreateEndpoint(ctx, endpoints.CreateEndpointRequest{
		OrgID:        orgID,
		Name:         "edge-ep-01",
		EnvType:      "docker_standalone",
		ConnectMode:  "seaport_agent",
		JoinToken:    tok.RawToken,
		Tags:         []string{"edge", "bkk"},
		IsSuperAdmin: true,
	})
	if err != nil {
		t.Fatalf("CreateEndpoint with JoinToken failed: %v", err)
	}
	if epRes.Commands.JoinToken != tok.RawToken {
		t.Fatalf("expected reused join token %q, got %q", tok.RawToken, epRes.Commands.JoinToken)
	}

	enrolled, err := hub.EnrollAgent(ctx, tok.RawToken, "seaport.local:8443")
	if err != nil {
		t.Fatalf("EnrollAgent failed: %v", err)
	}
	gotEp, err := svc.GetEndpoint(ctx, epRes.Endpoint.ID)
	if err != nil {
		t.Fatalf("GetEndpoint after EnrollAgent failed: %v", err)
	}
	if gotEp.NodeID != enrolled.NodeID {
		t.Fatalf("expected endpoint NodeID linked to %q after EnrollAgent, got %q", enrolled.NodeID, gotEp.NodeID)
	}

	// 3. ListTags with active endpoints + tags must not deadlock SQLite connection pool
	tags, err := svc.ListTags(ctx, orgID)
	if err != nil || len(tags) < 2 {
		t.Fatalf("ListTags failed or missing tags: %+v (err=%v)", tags, err)
	}

	// 4. Filtered ListEndpoints with no matches must return non-nil slice serializing as []
	emptyEps, err := svc.ListEndpoints(ctx, endpoints.ListFilter{OrgID: orgID, Search: "no-such-endpoint-xyz"})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(emptyEps)
	if string(raw) != "[]" {
		t.Fatalf("expected empty endpoint list JSON [], got %s", raw)
	}
}
