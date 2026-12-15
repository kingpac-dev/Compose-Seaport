package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/api"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/auth"
)

func TestMatchCron(t *testing.T) {
	ref := time.Date(2026, time.March, 15, 2, 30, 0, 0, time.UTC) // Sunday (Weekday=0)
	mon := time.Date(2026, time.March, 16, 10, 15, 0, 0, time.UTC) // Monday (Weekday=1)

	cases := []struct {
		expr string
		ts   time.Time
		want bool
	}{
		{"* * * * *", ref, true},
		{"30 2 * * *", ref, true},
		{"0 2 * * *", ref, false},
		{"*/15 8-18 * * 1-5", mon, true},
		{"*/15 8-18 * * 1-5", ref, false},
		{"30 2 * * 0", ref, true},
		{"30 2 * * 7", ref, true},
		{"15,30 2,10 * * *", ref, true},
		{"15,30 2,10 * * *", mon, true},
		{"invalid cron", ref, false},
		{"65 2 * * *", ref, false},
	}
	for _, tc := range cases {
		if got := api.MatchCron(tc.expr, tc.ts); got != tc.want {
			t.Errorf("MatchCron(%q, %s) = %v, want %v", tc.expr, tc.ts.Format(time.RFC3339), got, tc.want)
		}
	}
}

func TestRegistriesCRUDVaultAndCrossOrgIsolation(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()

	// Mock OCI Registry /v2/ server requiring Basic Auth
	mockReg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		u, p, ok := r.BasicAuth()
		if !ok || u != "ci-bot" || p != "pat-secret-xyz" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer mockReg.Close()

	// Setup Org A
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

	// Fetch Org A ID
	req := httptest.NewRequest(http.MethodGet, "/api/v1/orgs", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var orgs []struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &orgs)
	orgAID := orgs[0].ID

	// Create Org B + User B
	orgBBody, _ := json.Marshal(map[string]string{"name": "Org Beta", "slug": "org-beta"})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/orgs", bytes.NewReader(orgBBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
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

	loginBBody, _ := json.Marshal(map[string]string{"email": "userb@beta.local", "password": "BetaPassword123!"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(loginBBody)))
	var loginBResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &loginBResp)
	userBTok := loginBResp.Token

	// Create registry in Org A
	regBody, _ := json.Marshal(map[string]any{
		"org_id":   orgAID,
		"name":     "Internal Harbor",
		"provider": "harbor",
		"url":      mockReg.URL,
		"username": "ci-bot",
		"password": "pat-secret-xyz",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/registries", bytes.NewReader(regBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create registry failed: %d %s", rec.Code, rec.Body.String())
	}
	if bytes.Contains(rec.Body.Bytes(), []byte("pat-secret-xyz")) {
		t.Fatalf("registry create leaked plaintext password in response: %s", rec.Body.String())
	}
	var regItem struct {
		ID        string `json:"id"`
		HasSecret bool   `json:"has_secret"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &regItem)
	if !regItem.HasSecret {
		t.Fatalf("expected has_secret=true")
	}

	// List registries must never leak password
	req = httptest.NewRequest(http.MethodGet, "/api/v1/registries?org_id="+orgAID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || bytes.Contains(rec.Body.Bytes(), []byte("pat-secret-xyz")) || !bytes.Contains(rec.Body.Bytes(), []byte("Internal Harbor")) {
		t.Fatalf("list registries unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// Test registry connectivity & auth
	req = httptest.NewRequest(http.MethodPost, "/api/v1/registries/"+regItem.ID+"/test", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !bytes.Contains(rec.Body.Bytes(), []byte(`"auth_ok":true`)) {
		t.Fatalf("expected registry test auth_ok:true, got %d: %s", rec.Code, rec.Body.String())
	}

	// CWE-639 cross-org rejection for User B on Org A's registry
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/registries?org_id=" + orgAID},
		{http.MethodPut, "/api/v1/registries/" + regItem.ID},
		{http.MethodDelete, "/api/v1/registries/" + regItem.ID},
		{http.MethodPost, "/api/v1/registries/" + regItem.ID + "/test"},
	} {
		req = httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(`{"name":"hack"}`))
		req.Header.Set("Authorization", "Bearer "+userBTok)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("CWE-639 violation %s %s expected 403, got %d", tc.method, tc.path, rec.Code)
		}
	}

	// Update + Delete by owner
	req = httptest.NewRequest(http.MethodPut, "/api/v1/registries/"+regItem.ID, bytes.NewBufferString(`{"name":"Harbor Prod"}`))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || !bytes.Contains(rec.Body.Bytes(), []byte("Harbor Prod")) {
		t.Fatalf("update registry failed: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/registries/"+regItem.ID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("delete registry failed: %d %s", rec.Code, rec.Body.String())
	}
}

func TestDeploymentsHistoryBuildBackupDeleteGitOpsSyncAndPrune(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()

	setupBody, _ := json.Marshal(auth.SetupRequest{
		Email:    "admin@seaport.local",
		Password: "StrongPassword123!",
		OrgName:  "Ops Org",
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/setup/complete", bytes.NewReader(setupBody)))
	var setupResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &setupResp)
	tok := setupResp.Token

	req := httptest.NewRequest(http.MethodGet, "/api/v1/environments", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var envs []struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &envs)

	stackBody, _ := json.Marshal(map[string]any{
		"env_id":       envs[0].ID,
		"node_id":      "local-node",
		"project_slug": "core",
		"name":         "builder-app",
		"files": map[string]string{
			"compose_filename": "compose.yaml",
			"compose_yaml":     "services:\n  app:\n    image: nginx:alpine\n",
		},
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks", bytes.NewReader(stackBody))
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("create stack failed: %d %s", rec.Code, rec.Body.String())
	}
	var st struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &st)

	// 1. Deployments history initially returns [] (not null)
	req = httptest.NewRequest(http.MethodGet, "/api/v1/stacks/"+st.ID+"/deployments", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 || bytes.TrimSpace(rec.Body.Bytes())[0] != '[' {
		t.Fatalf("expected 200 JSON array on deployments history, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Trigger Zone 3 build job returns 202 Accepted
	buildBody, _ := json.Marshal(map[string]any{
		"builder":    "dockerfile",
		"image_tag":  "seaport/builder-app:v1",
		"scan_after": true,
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks/"+st.ID+"/build", bytes.NewReader(buildBody))
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 from POST /stacks/{id}/build, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Create + Delete backup policy
	bakBody, _ := json.Marshal(map[string]any{
		"stack_id":      st.ID,
		"schedule_cron": "0 3 * * *",
		"s3_bucket":     "ops-backups",
		"db_type":       "postgres",
		"db_service":    "db",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/backups/configs", bytes.NewReader(bakBody))
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("create backup config failed: %d %s", rec.Code, rec.Body.String())
	}
	var bakCfg struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &bakCfg)

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/backups/configs/"+bakCfg.ID, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("delete backup config failed: %d %s", rec.Code, rec.Body.String())
	}

	// 4. Create + Sync + Delete GitOps source
	gitBody, _ := json.Marshal(map[string]any{
		"stack_id": st.ID,
		"provider": "github",
		"repo_url": "https://github.com/kingpac-dev/compose-seaport",
		"branch":   "main",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/gitops/sources", bytes.NewReader(gitBody))
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("create gitops source failed: %d %s", rec.Code, rec.Body.String())
	}
	var gs struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &gs)

	req = httptest.NewRequest(http.MethodPost, "/api/v1/gitops/sources/"+gs.ID+"/sync", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 syncing gitops source, got %d: %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/gitops/sources/"+gs.ID, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("expected 200 deleting gitops source, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. Invalid prune kind must return 400
	req = httptest.NewRequest(http.MethodPost, "/api/v1/resources/prune", bytes.NewBufferString(`{"kind":"invalid"}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid prune kind, got %d: %s", rec.Code, rec.Body.String())
	}
}
