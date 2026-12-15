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
}
