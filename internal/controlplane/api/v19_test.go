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

func createStackFixtureForTest(t *testing.T, h http.Handler, tok, envID, nodeID, projSlug, name, dotEnv string) (id, diskPath string) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{
		"env_id":       envID,
		"node_id":      nodeID,
		"project_slug": projSlug,
		"name":         name,
		"files": map[string]string{
			"compose_filename": "compose.yaml",
			"compose_yaml":     "services:\n  web:\n    image: nginx:1.27-alpine\n",
			"dot_env":          dotEnv,
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/stacks", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create stack %s failed: %d %s", name, rec.Code, rec.Body.String())
	}
	var st struct {
		ID       string `json:"id"`
		DiskPath string `json:"disk_path"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &st)
	return st.ID, st.DiskPath
}

func TestBulkStackActionRBACAndMaintenanceSkip(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)
	viewerTok := createOrgViewerTokenForTest(t, h, adminTok, orgAID, "viewer-bulk@alpha.local")
	projSlug, envID := getDefaultProjectAndEnvForOrg(t, h, adminTok, orgAID)

	// Upsert a second runtime node in Org A and place it in maintenance mode.
	maintNodeID := "node-bulk-maint"
	if err := srv.Store.UpsertNode(context.Background(), &types.Node{
		ID: maintNodeID, OrgID: orgAID, Name: "bulk-maint-node", Role: "runtime", Status: "online", LastSeenAt: db.NowMillis(),
	}); err != nil {
		t.Fatalf("upsert maint node failed: %v", err)
	}

	s1ID, _ := createStackFixtureForTest(t, h, adminTok, envID, "local-node", projSlug, "bulk-one", "")
	s2ID := db.NewID()
	if err := srv.Store.UpsertStack(context.Background(), &types.Stack{
		ID: s2ID, EnvID: envID, NodeID: maintNodeID, ProjectSlug: projSlug,
		Name: "bulk-two", DiskPath: t.TempDir(), ProxyDriver: "caddy", RolloutStrategy: "zero_downtime", Status: "saved",
	}); err != nil {
		t.Fatalf("upsert stack bulk-two failed: %v", err)
	}

	req := httptest.NewRequest(http.MethodPut, "/api/v1/nodes/"+maintNodeID+"/maintenance", strings.NewReader(`{"maintenance":true}`))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("enable maintenance failed: %d %s", rec.Code, rec.Body.String())
	}

	// Viewer & cross-org User B rejected (403)
	bulkBody, _ := json.Marshal(map[string]any{"stack_ids": []string{s1ID, s2ID}, "action": "pull"})
	for _, tok := range []string{viewerTok, userBTok} {
		req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks/bulk-action", bytes.NewReader(bulkBody))
		req.Header.Set("Authorization", "Bearer "+tok)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for restricted token bulk-action, got %d %s", rec.Code, rec.Body.String())
		}
	}

	// Unsupported action rejected (400)
	badBody, _ := json.Marshal(map[string]any{"stack_ids": []string{s1ID}, "action": "destroy"})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks/bulk-action", bytes.NewReader(badBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 invalid bulk action, got %d", rec.Code)
	}

	// Admin bulk pull: s1 enqueued, s2 skipped due to maintenance
	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks/bulk-action", bytes.NewReader(bulkBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("bulk-action pull failed: %d %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Enqueued []struct {
			StackID string `json:"stack_id"`
			JobID   string `json:"job_id"`
		} `json:"enqueued"`
		Skipped []struct {
			StackID string `json:"stack_id"`
			Reason  string `json:"reason"`
		} `json:"skipped"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if len(resp.Enqueued) != 1 || resp.Enqueued[0].StackID != s1ID || resp.Enqueued[0].JobID == "" {
		t.Fatalf("expected 1 enqueued stack (%s), got %+v", s1ID, resp.Enqueued)
	}
	if len(resp.Skipped) != 1 || resp.Skipped[0].StackID != s2ID || !strings.Contains(resp.Skipped[0].Reason, "maintenance") {
		t.Fatalf("expected 1 maintenance-skipped stack (%s), got %+v", s2ID, resp.Skipped)
	}
}

func TestFleetDriftSummaryCWE639AndNoSecretLeak(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)
	viewerTok := createOrgViewerTokenForTest(t, h, adminTok, orgAID, "viewer-fleet@alpha.local")
	projSlug, envID := getDefaultProjectAndEnvForOrg(t, h, adminTok, orgAID)

	_, _ = createStackFixtureForTest(t, h, adminTok, envID, "local-node", projSlug, "fleet-clean", "")
	_, dirtyDisk := createStackFixtureForTest(t, h, adminTok, envID, "local-node", projSlug, "fleet-dirty", "KEY=init\n")

	if err := os.WriteFile(filepath.Join(dirtyDisk, "compose.yaml"), []byte("services:\n  web:\n    image: nginx:1.28-alpine\n"), 0o640); err != nil {
		t.Fatalf("write dirty compose failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dirtyDisk, ".env"), []byte("FLEET_SECRET=hidden-v19\n"), 0o600); err != nil {
		t.Fatalf("write dirty .env failed: %v", err)
	}

	// Viewer in Org A gets accurate counts without secret leakage.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/stacks/drift-summary?org_id="+orgAID, nil)
	req.Header.Set("Authorization", "Bearer "+viewerTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("drift-summary failed: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "hidden-v19") {
		t.Fatalf("fleet drift-summary leaked .env plaintext secret: %s", rec.Body.String())
	}
	var summary struct {
		Total       int `json:"total"`
		InSync      int `json:"in_sync"`
		Drifted     int `json:"drifted"`
		Unreachable int `json:"unreachable"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &summary)
	if summary.Total != 2 || summary.InSync != 1 || summary.Drifted != 1 {
		t.Fatalf("unexpected fleet drift summary: %+v", summary)
	}

	// CWE-639: User B sees 0 stacks from Org A.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/stacks/drift-summary?org_id="+orgAID, nil)
	req.Header.Set("Authorization", "Bearer "+userBTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("userB drift-summary unexpected status: %d", rec.Code)
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &summary)
	if summary.Total != 0 {
		t.Fatalf("CWE-639 expected userB total=0 for orgA, got %+v", summary)
	}
}

func TestSafeProjectAndEnvironmentDeleteGuards(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)
	viewerTok := createOrgViewerTokenForTest(t, h, adminTok, orgAID, "viewer-del@alpha.local")

	// Create dedicated project & custom environment.
	projBody, _ := json.Marshal(map[string]string{"org_id": orgAID, "name": "TempApp", "slug": "tempapp"})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/projects", bytes.NewReader(projBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create project failed: %d %s", rec.Code, rec.Body.String())
	}
	var proj struct {
		ID   string `json:"id"`
		Slug string `json:"slug"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &proj)

	envBody, _ := json.Marshal(map[string]string{"project_id": proj.ID, "name": "qa", "slug": "qa"})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/environments", bytes.NewReader(envBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create env failed: %d %s", rec.Code, rec.Body.String())
	}
	var qaEnv struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &qaEnv)

	stID, _ := createStackFixtureForTest(t, h, adminTok, qaEnv.ID, "local-node", proj.Slug, "temp-stack", "")

	// Viewer & User B rejected (403)
	for _, tok := range []string{viewerTok, userBTok} {
		for _, target := range []string{"/api/v1/environments/" + qaEnv.ID, "/api/v1/projects/" + proj.ID} {
			req = httptest.NewRequest(http.MethodDelete, target, nil)
			req.Header.Set("Authorization", "Bearer "+tok)
			rec = httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("expected 403 DELETE %s for restricted token, got %d", target, rec.Code)
			}
		}
	}

	// Admin blocked with 409 Conflict while active stack exists
	for _, target := range []string{"/api/v1/environments/" + qaEnv.ID, "/api/v1/projects/" + proj.ID} {
		req = httptest.NewRequest(http.MethodDelete, target, nil)
		req.Header.Set("Authorization", "Bearer "+adminTok)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusConflict {
			t.Fatalf("expected 409 Conflict deleting %s with active stack, got %d %s", target, rec.Code, rec.Body.String())
		}
	}

	// Delete stack -> DELETE env & DELETE project succeed (200)
	_ = srv.Store.DeleteStackRecord(context.Background(), stID)
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/environments/"+qaEnv.ID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 deleting empty env, got %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/projects/"+proj.ID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 deleting empty project, got %d %s", rec.Code, rec.Body.String())
	}
}
