package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

func createOrgViewerTokenForTest(t *testing.T, h http.Handler, adminTok, orgID, email string) string {
	t.Helper()
	viewerBody, _ := json.Marshal(map[string]string{
		"email":        email,
		"display_name": "Viewer User",
		"password":     "ViewerPass123!",
		"org_id":       orgID,
		"role":         "viewer",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/users", bytes.NewReader(viewerBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create viewer failed: %d %s", rec.Code, rec.Body.String())
	}
	loginBody, _ := json.Marshal(map[string]string{"email": email, "password": "ViewerPass123!"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(loginBody)))
	var resp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return resp.Token
}

func getDefaultProjectAndEnvForOrg(t *testing.T, h http.Handler, adminTok, orgID string) (projSlug, envID string) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/projects?org_id="+orgID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec := httptest.NewRecorder()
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
	return projects[0].Slug, envs[0].ID
}

func TestStackBundleImportRoundTripAndSecurity(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)
	viewerTok := createOrgViewerTokenForTest(t, h, adminTok, orgAID, "viewer-import@alpha.local")
	projSlug, envID := getDefaultProjectAndEnvForOrg(t, h, adminTok, orgAID)

	// Create org_admin in Org A (non-superadmin) to verify compose security check on import.
	orgAdminBody, _ := json.Marshal(map[string]string{
		"email":        "orgadmin-import@alpha.local",
		"display_name": "Org Admin Import",
		"password":     "AdminPass123!",
		"org_id":       orgAID,
		"role":         "org_admin",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/users", bytes.NewReader(orgAdminBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create org_admin failed: %d %s", rec.Code, rec.Body.String())
	}
	loginOA, _ := json.Marshal(map[string]string{"email": "orgadmin-import@alpha.local", "password": "AdminPass123!"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(loginOA)))
	var oaResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &oaResp)
	orgAdminTok := oaResp.Token

	// Create source stack with secret .env, then export with ?include_env=true.
	createBody, _ := json.Marshal(map[string]any{
		"env_id":       envID,
		"node_id":      "local-node",
		"project_slug": projSlug,
		"name":         "src-portable",
		"files": map[string]string{
			"compose_filename": "compose.yaml",
			"compose_yaml":     "services:\n  web:\n    image: nginx:1.27-alpine\n",
			"dot_env":          "API_SECRET=portable-secret-v18\n",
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

	req = httptest.NewRequest(http.MethodGet, "/api/v1/stacks/"+srcStack.ID+"/export?include_env=true", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("export failed: %d %s", rec.Code, rec.Body.String())
	}
	var exported map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &exported)

	// 1. Import with import_dot_env=false -> strips secret
	impStrip := map[string]any{
		"target_env_id":    envID,
		"target_node_id":   "local-node",
		"new_name":         "imp-stripped",
		"compose_filename": exported["compose_filename"],
		"compose_yaml":     exported["compose_yaml"],
		"dot_env":          exported["dot_env"],
		"import_dot_env":   false,
	}
	body, _ := json.Marshal(impStrip)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks/import", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("import stripped failed: %d %s", rec.Code, rec.Body.String())
	}
	var stStrip struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &stStrip)

	req = httptest.NewRequest(http.MethodGet, "/api/v1/stacks/"+stStrip.ID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "portable-secret-v18") {
		t.Fatalf("expected stripped .env on import_dot_env=false, got %d %s", rec.Code, rec.Body.String())
	}

	// 2. Import with import_dot_env=true -> preserves secret
	impEnv := map[string]any{
		"target_env_id":    envID,
		"target_node_id":   "local-node",
		"new_name":         "imp-with-env",
		"compose_filename": exported["compose_filename"],
		"compose_yaml":     exported["compose_yaml"],
		"dot_env":          exported["dot_env"],
		"import_dot_env":   true,
	}
	body, _ = json.Marshal(impEnv)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks/import", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("import with env failed: %d %s", rec.Code, rec.Body.String())
	}
	var stWithEnv struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &stWithEnv)

	req = httptest.NewRequest(http.MethodGet, "/api/v1/stacks/"+stWithEnv.ID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "portable-secret-v18") {
		t.Fatalf("expected preserved .env on import_dot_env=true, got %d %s", rec.Code, rec.Body.String())
	}

	// 3. Viewer & cross-org User B denied (403)
	for _, tok := range []string{viewerTok, userBTok} {
		impDeny := map[string]any{
			"target_env_id": envID,
			"new_name":      "imp-denied",
			"compose_yaml":  "services:\n  web:\n    image: nginx:alpine\n",
		}
		b, _ := json.Marshal(impDeny)
		req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks/import", bytes.NewReader(b))
		req.Header.Set("Authorization", "Bearer "+tok)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for restricted token on import, got %d %s", rec.Code, rec.Body.String())
		}
	}

	// 4. Non-superadmin importing privileged: true -> 403
	privBody, _ := json.Marshal(map[string]any{
		"target_env_id": envID,
		"new_name":      "imp-priv",
		"compose_yaml":  "services:\n  web:\n    image: nginx:alpine\n    privileged: true\n",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks/import", bytes.NewReader(privBody))
	req.Header.Set("Authorization", "Bearer "+orgAdminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-superadmin privileged compose import, got %d %s", rec.Code, rec.Body.String())
	}

	// 5. Importing onto maintenance node -> 409 Conflict
	maintNodeID := "node-maint-v18"
	if err := srv.Store.UpsertNode(context.Background(), &types.Node{
		ID: maintNodeID, OrgID: orgAID, Name: "maint-v18", Role: "runtime", Status: "online", LastSeenAt: db.NowMillis(),
	}); err != nil {
		t.Fatalf("upsert maint node failed: %v", err)
	}
	req = httptest.NewRequest(http.MethodPut, "/api/v1/nodes/"+maintNodeID+"/maintenance", strings.NewReader(`{"maintenance":true}`))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("enable maintenance failed: %d %s", rec.Code, rec.Body.String())
	}
	maintImp, _ := json.Marshal(map[string]any{
		"target_env_id":  envID,
		"target_node_id": maintNodeID,
		"new_name":       "imp-maint",
		"compose_yaml":   "services:\n  web:\n    image: nginx:alpine\n",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks/import", bytes.NewReader(maintImp))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict importing onto maintenance node, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestFileFirstDiskDriftDetectionAndSync(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)
	viewerTok := createOrgViewerTokenForTest(t, h, adminTok, orgAID, "viewer-drift@alpha.local")
	projSlug, envID := getDefaultProjectAndEnvForOrg(t, h, adminTok, orgAID)

	createBody, _ := json.Marshal(map[string]any{
		"env_id":       envID,
		"node_id":      "local-node",
		"project_slug": projSlug,
		"name":         "drift-stack",
		"files": map[string]string{
			"compose_filename": "compose.yaml",
			"compose_yaml":     "services:\n  web:\n    image: nginx:1.26-alpine\n",
			"dot_env":          "MODE=initial\n",
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/stacks", bytes.NewReader(createBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create stack failed: %d %s", rec.Code, rec.Body.String())
	}
	var st struct {
		ID       string `json:"id"`
		DiskPath string `json:"disk_path"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &st)

	// 1. Clean state -> reachable=true, drifted=false
	req = httptest.NewRequest(http.MethodGet, "/api/v1/stacks/"+st.ID+"/drift", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("initial drift check failed: %d %s", rec.Code, rec.Body.String())
	}
	var cleanDrift struct {
		Reachable bool `json:"reachable"`
		Drifted   bool `json:"drifted"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &cleanDrift)
	if !cleanDrift.Reachable || cleanDrift.Drifted {
		t.Fatalf("expected reachable=true drifted=false initially, got %+v", cleanDrift)
	}

	// 2. Simulate external CLI edit directly on disk
	if err := os.WriteFile(filepath.Join(st.DiskPath, "compose.yaml"), []byte("services:\n  web:\n    image: nginx:1.27-alpine\n"), 0o640); err != nil {
		t.Fatalf("direct compose.yaml write failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(st.DiskPath, ".env"), []byte("CLI_DRIFT_SECRET=do-not-leak-v18\n"), 0o600); err != nil {
		t.Fatalf("direct .env write failed: %v", err)
	}

	// 3. Viewer can inspect drift without leaking plaintext .env
	req = httptest.NewRequest(http.MethodGet, "/api/v1/stacks/"+st.ID+"/drift", nil)
	req.Header.Set("Authorization", "Bearer "+viewerTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("viewer drift check failed: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "do-not-leak-v18") {
		t.Fatalf("drift endpoint leaked plaintext .env secret: %s", rec.Body.String())
	}
	var dirtyDrift struct {
		Reachable      bool `json:"reachable"`
		Drifted        bool `json:"drifted"`
		ComposeDrifted bool `json:"compose_drifted"`
		EnvDrifted     bool `json:"env_drifted"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &dirtyDrift)
	if !dirtyDrift.Reachable || !dirtyDrift.Drifted || !dirtyDrift.ComposeDrifted || !dirtyDrift.EnvDrifted {
		t.Fatalf("expected all drift booleans true, got %+v", dirtyDrift)
	}

	// Cross-org denied (403)
	req = httptest.NewRequest(http.MethodGet, "/api/v1/stacks/"+st.ID+"/drift", nil)
	req.Header.Set("Authorization", "Bearer "+userBTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("CWE-639 expected 403 cross-org drift check, got %d", rec.Code)
	}

	// 4. Sync disk -> viewer rejected (403), admin succeeds & resolves drift
	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks/"+st.ID+"/sync-disk", nil)
	req.Header.Set("Authorization", "Bearer "+viewerTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 viewer sync-disk, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks/"+st.ID+"/sync-disk", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin sync-disk failed: %d %s", rec.Code, rec.Body.String())
	}
	var syncResp struct {
		Synced      bool `json:"synced"`
		RevisionNum int  `json:"revision_num"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &syncResp)
	if !syncResp.Synced || syncResp.RevisionNum < 2 {
		t.Fatalf("unexpected sync-disk response: %+v", syncResp)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/stacks/"+st.ID+"/drift", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	_ = json.Unmarshal(rec.Body.Bytes(), &cleanDrift)
	if cleanDrift.Drifted {
		t.Fatalf("expected drifted=false after sync-disk, got %+v", cleanDrift)
	}
}

func TestOrgQuotasAPIEnforcementAndRBAC(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)
	viewerTok := createOrgViewerTokenForTest(t, h, adminTok, orgAID, "viewer-quota@alpha.local")
	projSlug, envID := getDefaultProjectAndEnvForOrg(t, h, adminTok, orgAID)

	// 1. Default max_stacks=100
	req := httptest.NewRequest(http.MethodGet, "/api/v1/orgs/"+orgAID+"/quotas", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET quotas failed: %d %s", rec.Code, rec.Body.String())
	}
	var snap struct {
		MaxStacks      int     `json:"max_stacks"`
		CurrentStacks  int     `json:"current_stacks"`
		UtilizationPct float64 `json:"utilization_pct"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &snap)
	if snap.MaxStacks != 100 || snap.CurrentStacks != 0 {
		t.Fatalf("unexpected initial quota snapshot: %+v", snap)
	}

	// 2. Viewer and cross-org User B denied PUT (403)
	for _, tok := range []string{viewerTok, userBTok} {
		req = httptest.NewRequest(http.MethodPut, "/api/v1/orgs/"+orgAID+"/quotas", strings.NewReader(`{"max_stacks":5}`))
		req.Header.Set("Authorization", "Bearer "+tok)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 updating quota with restricted token, got %d", rec.Code)
		}
	}

	// 3. Invalid max_stacks=0 rejected (400)
	req = httptest.NewRequest(http.MethodPut, "/api/v1/orgs/"+orgAID+"/quotas", strings.NewReader(`{"max_stacks":0}`))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for max_stacks=0, got %d", rec.Code)
	}

	// 4. Create 1 stack, set max_stacks=1 -> utilization_pct=100, second stack blocked (403)
	s1Body, _ := json.Marshal(map[string]any{
		"env_id":       envID,
		"node_id":      "local-node",
		"project_slug": projSlug,
		"name":         "quota-one",
		"files": map[string]string{
			"compose_filename": "compose.yaml",
			"compose_yaml":     "services:\n  web:\n    image: nginx:alpine\n",
		},
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks", bytes.NewReader(s1Body))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create stack 1 failed: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPut, "/api/v1/orgs/"+orgAID+"/quotas", strings.NewReader(`{"max_stacks":1}`))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT max_stacks=1 failed: %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &snap)
	if snap.MaxStacks != 1 || snap.CurrentStacks != 1 || snap.UtilizationPct != 100 {
		t.Fatalf("expected 1/1 (100%%) utilization, got %+v", snap)
	}

	s2Import, _ := json.Marshal(map[string]any{
		"target_env_id": envID,
		"new_name":      "quota-two",
		"compose_yaml":  "services:\n  web:\n    image: nginx:alpine\n",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks/import", bytes.NewReader(s2Import))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "quota exceeded") {
		t.Fatalf("expected 403 quota exceeded for 2nd stack, got %d %s", rec.Code, rec.Body.String())
	}

	// 5. Raise max_stacks=5 -> 2nd stack import succeeds (201)
	req = httptest.NewRequest(http.MethodPut, "/api/v1/orgs/"+orgAID+"/quotas", strings.NewReader(`{"max_stacks":5}`))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("raise max_stacks=5 failed: %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks/import", bytes.NewReader(s2Import))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 after raising quota, got %d %s", rec.Code, rec.Body.String())
	}
}
