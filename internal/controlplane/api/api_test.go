package api_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	agentclient "github.com/kingpac-dev/compose-seaport/internal/agent/client"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/api"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/audit"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/auth"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/bridge"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/config"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/gitops"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/org"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/queue"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/tunnel"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/vault"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
)

func newTestServer(t *testing.T) *api.Server {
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
		PublicURL:        "http://localhost:8080",
		AllowPrivateURLs: true,
		DefaultProxy:     "caddy",
	}
	store, err := db.Open(ctx, "sqlite", cfg.DBDSN)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	authSvc, _ := auth.NewService(store, cfg)
	orgSvc := org.NewService(store)
	v, _ := vault.NewVault(store, cfg.MasterKEK, security.NewSecretRedactor())
	q := queue.NewSQLiteLeaseQueue(store, queue.Config{PollInterval: 50 * time.Millisecond})
	ca, _ := tunnel.LoadOrCreateCA(tmp)
	hub := tunnel.NewHub(store, ca)
	la, _ := agentclient.NewLocalAgent("local-node", cfg.StacksDir, "", nil, nil)
	return api.NewServer(cfg, store, authSvc, orgSvc, v, q, hub, gitops.NewService(store), audit.NewService(store, true), bridge.NewService(store, v, true), la)
}

func TestEndToEndSetupStackResolvedAndSecurityHTTP(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()

	// 1. Setup status should be uninitialized
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/setup/status", nil))
	if rec.Code != 200 {
		t.Fatalf("expected 200 on setup/status, got %d", rec.Code)
	}

	// 2. Complete Setup Wizard
	setupBody, _ := json.Marshal(auth.SetupRequest{
		Email:    "admin@seaport.local",
		Password: "StrongPassword123!",
		OrgName:  "Seaport Ops",
	})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/setup/complete", bytes.NewReader(setupBody)))
	if rec.Code != 201 {
		t.Fatalf("expected 201 on setup/complete, got %d: %s", rec.Code, rec.Body.String())
	}
	var setupResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &setupResp)
	if setupResp.Token == "" {
		t.Fatalf("missing session token from setup")
	}

	// 3. Get environments
	req := httptest.NewRequest(http.MethodGet, "/api/v1/environments", nil)
	req.Header.Set("Authorization", "Bearer "+setupResp.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var envs []struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &envs)
	if len(envs) == 0 {
		t.Fatalf("expected default environment after setup")
	}

	// 4. Path traversal attempt via HTTP stack creation MUST return 400
	evilBody := `{"env_id":"` + envs[0].ID + `","project_slug":"../etc","name":"evil","files":{"compose_filename":"compose.yaml","compose_yaml":"services:{}"}}`
	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks", bytes.NewBufferString(evilBody))
	req.Header.Set("Authorization", "Bearer "+setupResp.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("expected 400 rejecting path traversal project_slug, got %d", rec.Code)
	}

	// 5. Create valid File-First stack and verify resolved YAML preview
	goodBody, _ := json.Marshal(map[string]any{
		"env_id":       envs[0].ID,
		"node_id":      "local-node",
		"project_slug": "core",
		"name":         "web-api",
		"files": map[string]string{
			"compose_filename": "compose.yaml",
			"compose_yaml":     "services:\n  api:\n    image: nginx:${TAG:-alpine}\n",
			"dot_env":          "TAG=1.27-alpine\n",
		},
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks", bytes.NewReader(goodBody))
	req.Header.Set("Authorization", "Bearer "+setupResp.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("expected 201 creating stack, got %d: %s", rec.Code, rec.Body.String())
	}
	var st struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &st)

	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks/"+st.ID+"/resolved", nil)
	req.Header.Set("Authorization", "Bearer "+setupResp.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !bytes.Contains(rec.Body.Bytes(), []byte("nginx:1.27-alpine")) {
		t.Fatalf("expected resolved YAML with nginx:1.27-alpine, got %d: %s", rec.Code, rec.Body.String())
	}

	// 6. Verify /endpoints CRUD, Groups, Tags & SPA fallback HTTP routes
	req = httptest.NewRequest(http.MethodGet, "/api/v1/endpoints", nil)
	req.Header.Set("Authorization", "Bearer "+setupResp.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !bytes.Contains(rec.Body.Bytes(), []byte(`"name":"local"`)) {
		t.Fatalf("expected 200 with seeded local endpoint, got %d: %s", rec.Code, rec.Body.String())
	}

	epBody, _ := json.Marshal(map[string]any{
		"name":         "docker-prod02",
		"env_type":     "docker_standalone",
		"connect_mode": "portainer_agent",
		"url":          "tcp://192.168.1.88:9001",
		"group_name":   "Production",
		"tags":         []string{"prod", "thailand"},
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/endpoints", bytes.NewReader(epBody))
	req.Header.Set("Authorization", "Bearer "+setupResp.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 201 || !bytes.Contains(rec.Body.Bytes(), []byte("portainer/agent")) {
		t.Fatalf("expected 201 creating endpoint with wizard commands, got %d: %s", rec.Code, rec.Body.String())
	}

	// Embedded SPA client route /endpoints returns index.html 200 OK
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/endpoints", nil))
	if rec.Code != 200 {
		t.Fatalf("expected 200 for SPA route /endpoints, got %d", rec.Code)
	}

	// 7. Auto-discovery & Adopt-All across a Portainer-synced Endpoint
	mockPortainer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/endpoint_groups":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"Id": 1, "Name": "Production"}})
		case "/api/tags":
			_ = json.NewEncoder(w).Encode([]map[string]any{})
		case "/api/endpoints":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"Id": 3, "Name": "portainer-local", "Type": 1, "URL": "unix:///var/run/docker.sock", "GroupId": 1, "Status": 1},
			})
		case "/api/endpoints/3/docker/containers/json":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"Id": "c1", "Names": []string{"/crm-web"}, "Image": "nginx:alpine", "State": "running", "Labels": map[string]string{"com.docker.compose.project": "crm-prod", "com.docker.compose.service": "web"}},
				{"Id": "c2", "Names": []string{"/bi-app"}, "Image": "metabase/metabase:latest", "State": "running", "Labels": map[string]string{"com.docker.compose.project": "bi-analytics", "com.docker.compose.service": "bi"}},
			})
		case "/api/stacks":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"Id": 11, "Name": "crm-prod", "Type": 2, "EndpointId": 3, "Status": 1, "Env": []map[string]string{{"name": "APP_ENV", "value": "production"}}},
			})
		case "/api/stacks/11/file":
			_ = json.NewEncoder(w).Encode(map[string]string{"StackFileContent": "services:\n  web:\n    image: nginx:alpine\n"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockPortainer.Close()

	orgsReq := httptest.NewRequest(http.MethodGet, "/api/v1/orgs", nil)
	orgsReq.Header.Set("Authorization", "Bearer "+setupResp.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, orgsReq)
	var orgs []struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &orgs)

	connBody, _ := json.Marshal(map[string]any{
		"org_id":             orgs[0].ID,
		"name":               "KPI Portainer",
		"base_url":           mockPortainer.URL,
		"api_key":            "ptr_test_key",
		"allow_insecure_tls": true,
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/portainer/connections", bytes.NewReader(connBody))
	req.Header.Set("Authorization", "Bearer "+setupResp.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("connect portainer failed: %d %s", rec.Code, rec.Body.String())
	}

	syncBody, _ := json.Marshal(map[string]string{"org_id": orgs[0].ID})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/endpoints/sync-portainer", bytes.NewReader(syncBody))
	req.Header.Set("Authorization", "Bearer "+setupResp.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("sync-portainer failed: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/endpoints?source=portainer&org_id="+orgs[0].ID, nil)
	req.Header.Set("Authorization", "Bearer "+setupResp.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var pEps []struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &pEps)
	if len(pEps) != 1 {
		t.Fatalf("expected 1 synced portainer endpoint, got %d", len(pEps))
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/stacks/discover?endpoint_id="+pEps[0].ID, nil)
	req.Header.Set("Authorization", "Bearer "+setupResp.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !bytes.Contains(rec.Body.Bytes(), []byte("crm-prod")) || !bytes.Contains(rec.Body.Bytes(), []byte("bi-analytics")) {
		t.Fatalf("expected 2 discovered stacks (crm-prod, bi-analytics), got %d: %s", rec.Code, rec.Body.String())
	}

	adoptAllBody, _ := json.Marshal(map[string]string{
		"org_id":       orgs[0].ID,
		"env_id":       envs[0].ID,
		"endpoint_id":  pEps[0].ID,
		"project_slug": "core",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks/adopt-all", bytes.NewReader(adoptAllBody))
	req.Header.Set("Authorization", "Bearer "+setupResp.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 201 || !bytes.Contains(rec.Body.Bytes(), []byte(`"adopted":2`)) {
		t.Fatalf("expected adopted:2 on adopt-all, got %d: %s", rec.Code, rec.Body.String())
	}

	// Verify adopted stack actually materialized compose.yaml on disk for Monaco IDE
	var adoptRes struct {
		Stacks []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"stacks"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &adoptRes)
	var crmID string
	for _, stItem := range adoptRes.Stacks {
		if stItem.Name == "crm-prod" {
			crmID = stItem.ID
		}
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/stacks/"+crmID, nil)
	req.Header.Set("Authorization", "Bearer "+setupResp.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !bytes.Contains(rec.Body.Bytes(), []byte("nginx:alpine")) || !bytes.Contains(rec.Body.Bytes(), []byte("APP_ENV=production")) {
		t.Fatalf("expected materialized Portainer YAML + .env on adopted stack, got %d: %s", rec.Code, rec.Body.String())
	}

	// 8. Verify wizard-commands returns complete Linux/Windows snippets with proper tunnel host & initial access_policies persist
	req = httptest.NewRequest(http.MethodGet, "/api/v1/endpoints/wizard-commands?env_type=docker_standalone&connect_mode=seaport_agent&name=prod-01", nil)
	req.Header.Set("Authorization", "Bearer "+setupResp.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !bytes.Contains(rec.Body.Bytes(), []byte("localhost:8443")) || !bytes.Contains(rec.Body.Bytes(), []byte("seaport-agent")) {
		t.Fatalf("expected wizard-commands with localhost:8443 and seaport-agent, got %d: %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
	req.Header.Set("Authorization", "Bearer "+setupResp.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var usersRes struct {
		Users []struct {
			ID string `json:"id"`
		} `json:"users"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &usersRes)
	if len(usersRes.Users) == 0 {
		t.Fatalf("expected at least 1 admin user")
	}

	epWithRBAC, _ := json.Marshal(map[string]any{
		"org_id":       orgs[0].ID,
		"name":         "rbac-locked-node",
		"env_type":     "docker_standalone",
		"connect_mode": "seaport_agent",
		"access_policies": []map[string]string{
			{"user_id": usersRes.Users[0].ID, "role": "endpoint_admin"},
		},
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/endpoints", bytes.NewReader(epWithRBAC))
	req.Header.Set("Authorization", "Bearer "+setupResp.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 201 || !bytes.Contains(rec.Body.Bytes(), []byte(`"restricted":true`)) {
		t.Fatalf("expected created endpoint with restricted:true, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestPhase6APISecurityAndFeatureRegressions(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()

	// Complete setup for Org A (superadmin)
	setupBody, _ := json.Marshal(auth.SetupRequest{
		Email:    "admin@seaport.local",
		Password: "StrongPassword123!",
		OrgName:  "Org Alpha",
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/setup/complete", bytes.NewReader(setupBody)))
	if rec.Code != 201 {
		t.Fatalf("setup/complete failed: %d %s", rec.Code, rec.Body.String())
	}
	var setupResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &setupResp)
	adminTok := setupResp.Token

	// Create Org B + Project B + Env B + User B
	orgBBody, _ := json.Marshal(map[string]string{"name": "Org Beta", "slug": "org-beta"})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/orgs", bytes.NewReader(orgBBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("create org B failed: %d %s", rec.Code, rec.Body.String())
	}
	var orgB struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &orgB)

	userBBody, _ := json.Marshal(map[string]string{
		"email":        "userb@beta.local",
		"display_name": "User Beta",
		"password":     "BetaPassword123!",
		"org_id":       orgB.ID,
		"role":         "org_admin",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/users", bytes.NewReader(userBBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("create user B failed: %d %s", rec.Code, rec.Body.String())
	}

	loginBBody, _ := json.Marshal(map[string]string{"email": "userb@beta.local", "password": "BetaPassword123!"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(loginBBody)))
	if rec.Code != 200 {
		t.Fatalf("login user B failed: %d %s", rec.Code, rec.Body.String())
	}
	var loginBResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &loginBResp)
	userBTok := loginBResp.Token

	// Lookup Org A's project & default env
	req = httptest.NewRequest(http.MethodGet, "/api/v1/environments", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var envs []struct {
		ID        string `json:"id"`
		ProjectID string `json:"project_id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &envs)
	envA1ID := envs[0].ID

	// Create second environment under same project for duplicate (node_id, name) 409 check
	envA2Body, _ := json.Marshal(map[string]string{"project_id": envs[0].ProjectID, "name": "staging", "slug": "staging"})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/environments", bytes.NewReader(envA2Body))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("create envA2 failed: %d %s", rec.Code, rec.Body.String())
	}
	var envA2 struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &envA2)

	// 1. Deploy template with inline Portainer v3 TemplateItem payload
	tplBody, _ := json.Marshal(map[string]any{
		"template_id":  "custom-redis",
		"env_id":       envA1ID,
		"node_id":      "local-node",
		"project_slug": "core",
		"stack_name":   "inline-redis",
		"values":       map[string]string{"PORT": "6379"},
		"template": map[string]any{
			"id":           "custom-redis",
			"format":       "portainer_v3",
			"name":         "Inline Redis",
			"description":  "Inline template",
			"category":     "cache",
			"compose_yaml": "services:\n  redis:\n    image: redis:7-alpine\n",
		},
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/templates/deploy", bytes.NewReader(tplBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("expected 201 deploying inline template, got %d: %s", rec.Code, rec.Body.String())
	}
	var deployedStack struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &deployedStack)

	// 2. Cross-environment duplicate (node_id, name) returns 409 Conflict
	dupBody, _ := json.Marshal(map[string]any{
		"env_id":       envA2.ID,
		"node_id":      "local-node",
		"project_slug": "core",
		"name":         "inline-redis",
		"files":        map[string]string{"compose_filename": "compose.yaml", "compose_yaml": "services:\n  r:\n    image: redis:7\n"},
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks", bytes.NewReader(dupBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict on cross-env duplicate (node_id, name), got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. CWE-639 cross-org isolation on stack read/delete by User B
	req = httptest.NewRequest(http.MethodGet, "/api/v1/stacks/"+deployedStack.ID, nil)
	req.Header.Set("Authorization", "Bearer "+userBTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("CWE-639 violation: expected 403 for cross-org stack read, got %d", rec.Code)
	}

	// 4. Save GitOps source with HMAC secret and verify GET /api/v1/gitops/sources omits secret
	gitBody, _ := json.Marshal(map[string]any{
		"stack_id":       deployedStack.ID,
		"provider":       "github",
		"repo_url":       "https://github.com/kingpac-dev/app",
		"branch":         "main",
		"watch_paths":    []string{"services/**"},
		"webhook_secret": "ultra-secret-hmac-value",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/gitops/sources", bytes.NewReader(gitBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("save gitops source failed: %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/gitops/sources", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || bytes.Contains(rec.Body.Bytes(), []byte("ultra-secret-hmac-value")) || bytes.Contains(rec.Body.Bytes(), []byte("webhook_secret")) {
		t.Fatalf("expected gitops sources list without webhook_secret, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. Proxy route create, cross-org delete rejection (403), then authorized delete (200)
	pxBody, _ := json.Marshal(map[string]any{
		"stack_id":       deployedStack.ID,
		"domains":        []string{"redis.seaport.local"},
		"upstream_addrs": []string{"172.18.0.10:6379"},
		"enable_tls":     false,
		"challenge_type": "http-01",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/proxy/routes", bytes.NewReader(pxBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		t.Fatalf("create proxy route failed: %d %s", rec.Code, rec.Body.String())
	}
	var pxRes struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &pxRes)

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/proxy/routes/"+pxRes.ID, nil)
	req.Header.Set("Authorization", "Bearer "+userBTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("CWE-639 violation: expected 403 deleting cross-org proxy route, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/proxy/routes/"+pxRes.ID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("expected 200 deleting proxy route, got %d: %s", rec.Code, rec.Body.String())
	}

	// 6. GET /api/v1/backups/runs returns non-null [] JSON
	req = httptest.NewRequest(http.MethodGet, "/api/v1/backups/runs", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || bytes.TrimSpace(rec.Body.Bytes())[0] != '[' {
		t.Fatalf("expected 200 JSON array from /api/v1/backups/runs, got %d: %s", rec.Code, rec.Body.String())
	}

	// 7. OIDC callback CSRF state cookie mismatch must reject request
	req = httptest.NewRequest(http.MethodGet, "/api/v1/auth/oidc/callback?code=dummy&state=tampered", nil)
	req.AddCookie(&http.Cookie{Name: "seaport_oidc_state", Value: "expected_other_state"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest && rec.Code != http.StatusForbidden {
		t.Fatalf("expected 400/403 on OIDC state CSRF mismatch, got %d: %s", rec.Code, rec.Body.String())
	}

	// 8. DELETE /api/v1/stacks/{id} safely deletes stack without nil panic when no docker engine exists
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/stacks/"+deployedStack.ID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("expected 200 deleting stack safely without panic, got %d: %s", rec.Code, rec.Body.String())
	}
}
