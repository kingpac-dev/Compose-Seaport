package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

func TestStackPromoteCloneAndExportSecurity(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)

	// Create viewer user in Org A.
	viewerBody, _ := json.Marshal(map[string]string{
		"email":        "viewer-v17@alpha.local",
		"display_name": "Viewer V17",
		"password":     "ViewerPass123!",
		"org_id":       orgAID,
		"role":         "viewer",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/users", bytes.NewReader(viewerBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create viewer failed: %d %s", rec.Code, rec.Body.String())
	}
	loginVBody, _ := json.Marshal(map[string]string{"email": "viewer-v17@alpha.local", "password": "ViewerPass123!"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(loginVBody)))
	var loginVResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &loginVResp)
	viewerTok := loginVResp.Token

	// Fetch Org A default project and environment, then create a second target environment.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/projects?org_id="+orgAID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var projects []struct {
		ID   string `json:"id"`
		Slug string `json:"slug"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &projects)

	req = httptest.NewRequest(http.MethodGet, "/api/v1/environments?project_id="+projects[0].ID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var envs []struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &envs)
	srcEnvID := envs[0].ID

	targetEnvBody, _ := json.Marshal(map[string]string{
		"project_id": projects[0].ID,
		"name":       "staging",
		"slug":       "staging",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/environments", bytes.NewReader(targetEnvBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create target env failed: %d %s", rec.Code, rec.Body.String())
	}
	var targetEnv struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &targetEnv)

	// Create source stack with secret .env
	createBody, _ := json.Marshal(map[string]any{
		"env_id":       srcEnvID,
		"node_id":      "local-node",
		"project_slug": projects[0].Slug,
		"name":         "app-alpha",
		"files": map[string]string{
			"compose_filename": "compose.yaml",
			"compose_yaml":     "services:\n  web:\n    image: nginx:1.27-alpine\n",
			"dot_env":          "SECRET_TOKEN=super-secret-v17\n",
		},
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks", bytes.NewReader(createBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create source stack failed: %d %s", rec.Code, rec.Body.String())
	}
	var srcStack struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &srcStack)

	// 1. Clone with include_dot_env=false strips .env secrets
	cloneStripBody, _ := json.Marshal(map[string]any{
		"target_env_id":   targetEnv.ID,
		"target_node_id":  "local-node",
		"new_name":        "app-staging-stripped",
		"include_dot_env": false,
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks/"+srcStack.ID+"/clone", bytes.NewReader(cloneStripBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("clone stripped failed: %d %s", rec.Code, rec.Body.String())
	}
	var clonedStripped struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &clonedStripped)

	req = httptest.NewRequest(http.MethodGet, "/api/v1/stacks/"+clonedStripped.ID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("get cloned stripped stack failed: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "super-secret-v17") {
		t.Fatalf("expected .env secret stripped on clone with include_dot_env=false, got: %s", rec.Body.String())
	}

	// 2. Clone with include_dot_env=true copies .env for writer
	cloneCopyBody, _ := json.Marshal(map[string]any{
		"target_env_id":   targetEnv.ID,
		"target_node_id":  "local-node",
		"new_name":        "app-staging-with-env",
		"include_dot_env": true,
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks/"+srcStack.ID+"/clone", bytes.NewReader(cloneCopyBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("clone with env failed: %d %s", rec.Code, rec.Body.String())
	}
	var clonedEnv struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &clonedEnv)

	req = httptest.NewRequest(http.MethodGet, "/api/v1/stacks/"+clonedEnv.ID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("get cloned stack with env failed: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "super-secret-v17") {
		t.Fatalf("expected .env secret copied when include_dot_env=true, got: %s", rec.Body.String())
	}

	// 3. Export bundle strips .env by default, includes for writer when ?include_env=true
	req = httptest.NewRequest(http.MethodGet, "/api/v1/stacks/"+srcStack.ID+"/export", nil)
	req.Header.Set("Authorization", "Bearer "+viewerTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("viewer default export failed: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Header().Get("Content-Disposition"), "stack-app-alpha.json") {
		t.Fatalf("expected Content-Disposition attachment filename, got %q", rec.Header().Get("Content-Disposition"))
	}
	if strings.Contains(rec.Body.String(), "super-secret-v17") || !strings.Contains(rec.Body.String(), "nginx:1.27-alpine") {
		t.Fatalf("expected compose_yaml present and .env stripped in default export, got: %s", rec.Body.String())
	}

	// Viewer cannot export ?include_env=true (403)
	req = httptest.NewRequest(http.MethodGet, "/api/v1/stacks/"+srcStack.ID+"/export?include_env=true", nil)
	req.Header.Set("Authorization", "Bearer "+viewerTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for viewer ?include_env=true, got %d", rec.Code)
	}

	// Admin can export ?include_env=true
	req = httptest.NewRequest(http.MethodGet, "/api/v1/stacks/"+srcStack.ID+"/export?include_env=true", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "super-secret-v17") {
		t.Fatalf("expected 200 with .env for admin export, got %d %s", rec.Code, rec.Body.String())
	}

	// 4. Cross-org CWE-639 isolation on clone and export (403)
	req = httptest.NewRequest(http.MethodGet, "/api/v1/stacks/"+srcStack.ID+"/export", nil)
	req.Header.Set("Authorization", "Bearer "+userBTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("CWE-639 expected 403 cross-org export, got %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks/"+srcStack.ID+"/clone", bytes.NewReader(cloneStripBody))
	req.Header.Set("Authorization", "Bearer "+userBTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("CWE-639 expected 403 cross-org clone, got %d", rec.Code)
	}

	// 5. Cloning onto a node in maintenance mode returns 409 Conflict
	maintNodeID := "node-maint-v17"
	if err := srv.Store.UpsertNode(context.Background(), &types.Node{
		ID: maintNodeID, OrgID: orgAID, Name: "maint-worker", Role: "runtime", Status: "online", LastSeenAt: db.NowMillis(),
	}); err != nil {
		t.Fatalf("upsert maint node failed: %v", err)
	}
	req = httptest.NewRequest(http.MethodPut, "/api/v1/nodes/"+maintNodeID+"/maintenance", strings.NewReader(`{"maintenance":true}`))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("enable maintenance on target node failed: %d %s", rec.Code, rec.Body.String())
	}
	maintCloneBody, _ := json.Marshal(map[string]any{
		"target_env_id":  targetEnv.ID,
		"target_node_id": maintNodeID,
		"new_name":       "app-on-maint",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks/"+srcStack.ID+"/clone", bytes.NewReader(maintCloneBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict cloning onto maintenance node, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestSystemStatusRBACAndRuntimeMetrics(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, _ := setupTwoOrgsForV12(t, h)

	// Create viewer user in Org A.
	viewerBody, _ := json.Marshal(map[string]string{
		"email":        "viewer-sys@alpha.local",
		"display_name": "Viewer Sys",
		"password":     "ViewerPass123!",
		"org_id":       orgAID,
		"role":         "viewer",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/users", bytes.NewReader(viewerBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create viewer failed: %d %s", rec.Code, rec.Body.String())
	}
	loginVBody, _ := json.Marshal(map[string]string{"email": "viewer-sys@alpha.local", "password": "ViewerPass123!"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(loginVBody)))
	var loginVResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &loginVResp)

	// Viewer rejected (403)
	req = httptest.NewRequest(http.MethodGet, "/api/v1/system/status", nil)
	req.Header.Set("Authorization", "Bearer "+loginVResp.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for viewer /api/v1/system/status, got %d", rec.Code)
	}

	// Superadmin gets runtime footprint & DB entity counts
	req = httptest.NewRequest(http.MethodGet, "/api/v1/system/status", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for superadmin /api/v1/system/status, got %d %s", rec.Code, rec.Body.String())
	}
	var status struct {
		Version    string         `json:"version"`
		GoVersion  string         `json:"go_version"`
		Goroutines int            `json:"goroutines"`
		Counts     map[string]int `json:"counts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode system status failed: %v", err)
	}
	if (!strings.HasPrefix(status.Version, "1.") && !strings.HasPrefix(status.Version, "2.")) || status.GoVersion == "" || status.Goroutines <= 0 || status.Counts["orgs"] < 2 {
		t.Fatalf("unexpected system status payload: %+v", status)
	}
}
