package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSecurityPostureScorecardRBACAndComposeLint(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)
	viewerTok := createOrgViewerTokenForTest(t, h, adminTok, orgAID, "viewer-posture@alpha.local")
	projSlug, envID := getDefaultProjectAndEnvForOrg(t, h, adminTok, orgAID)

	// 1. Viewer & cross-org User B denied (403)
	for _, tok := range []string{viewerTok, userBTok} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/security/posture?org_id="+orgAID, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for restricted token on security posture, got %d %s", rec.Code, rec.Body.String())
		}
	}

	// 2. Superadmin gets 100-pt scorecard with 8 checks
	req := httptest.NewRequest(http.MethodGet, "/api/v1/security/posture?org_id="+orgAID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/security/posture failed: %d %s", rec.Code, rec.Body.String())
	}
	var posture struct {
		MaxScore int    `json:"max_score"`
		Score    int    `json:"score"`
		Grade    string `json:"grade"`
		Checks   []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"checks"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &posture)
	if posture.MaxScore != 100 || len(posture.Checks) != 8 || posture.Grade == "" {
		t.Fatalf("unexpected security posture response: %+v", posture)
	}

	// 3. Create privileged stack with secret .env -> compose_lint fails, zero secret leak
	createBody, _ := json.Marshal(map[string]any{
		"env_id":       envID,
		"node_id":      "local-node",
		"project_slug": projSlug,
		"name":         "priv-posture",
		"files": map[string]string{
			"compose_filename": "compose.yaml",
			"compose_yaml":     "services:\n  web:\n    image: nginx:1.27\n    privileged: true\n",
			"dot_env":          "POSTURE_SECRET=must-not-leak-v20\n",
		},
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks", bytes.NewReader(createBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create privileged stack failed: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/security/posture?org_id="+orgAID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("re-run security posture failed: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "must-not-leak-v20") {
		t.Fatalf("security posture leaked .env secret!")
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &posture)
	foundFail := false
	for _, c := range posture.Checks {
		if c.ID == "compose_lint" && c.Status == "fail" {
			foundFail = true
		}
	}
	if !foundFail {
		t.Fatalf("expected compose_lint=fail for privileged stack, got %+v", posture.Checks)
	}
}

func TestRoleBindingRevocationAndNotificationToggle(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)
	viewerTok := createOrgViewerTokenForTest(t, h, adminTok, orgAID, "viewer-rbac@alpha.local")

	// Find the viewer user's role binding ID via GET /api/v1/users.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/users failed: %d %s", rec.Code, rec.Body.String())
	}
	var usersResp struct {
		Users []struct {
			ID    string `json:"id"`
			Email string `json:"email"`
		} `json:"users"`
		Bindings []struct {
			ID     string `json:"id"`
			UserID string `json:"user_id"`
			OrgID  string `json:"org_id"`
			Role   string `json:"role"`
		} `json:"bindings"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &usersResp)
	var viewerUserID, targetBindingID string
	for _, u := range usersResp.Users {
		if u.Email == "viewer-rbac@alpha.local" {
			viewerUserID = u.ID
		}
	}
	for _, b := range usersResp.Bindings {
		if b.UserID == viewerUserID && b.OrgID == orgAID {
			targetBindingID = b.ID
		}
	}
	if targetBindingID == "" {
		t.Fatalf("could not find role binding for viewer-rbac@alpha.local")
	}

	// Viewer & User B rejected from revoking role bindings (403)
	for _, tok := range []string{viewerTok, userBTok} {
		req = httptest.NewRequest(http.MethodDelete, "/api/v1/rbac/bindings/"+targetBindingID, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 revoking binding with restricted token, got %d", rec.Code)
		}
	}

	// Admin revokes binding -> 200; second delete -> 404
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/rbac/bindings/"+targetBindingID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE role binding failed: %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/rbac/bindings/"+targetBindingID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 deleting already-removed binding, got %d", rec.Code)
	}

	// Notification toggle (pause / resume)
	viewerTok2 := createOrgViewerTokenForTest(t, h, adminTok, orgAID, "viewer-notif@alpha.local")
	chBody, _ := json.Marshal(map[string]string{
		"org_id":     orgAID,
		"kind":       "webhook",
		"name":       "OpsHook",
		"target_url": "https://hooks.example.com/v20",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/notifications", bytes.NewReader(chBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/notifications failed: %d %s", rec.Code, rec.Body.String())
	}
	var ch struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &ch)

	for _, tok := range []string{viewerTok2, userBTok} {
		req = httptest.NewRequest(http.MethodPatch, "/api/v1/notifications/"+ch.ID, strings.NewReader(`{"enabled":false}`))
		req.Header.Set("Authorization", "Bearer "+tok)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 toggling channel with restricted token, got %d", rec.Code)
		}
	}

	req = httptest.NewRequest(http.MethodPatch, "/api/v1/notifications/"+ch.ID, strings.NewReader(`{"enabled":false}`))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":false`) {
		t.Fatalf("pause notification channel failed: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPatch, "/api/v1/notifications/"+ch.ID, strings.NewReader(`{"enabled":true}`))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":true`) {
		t.Fatalf("resume notification channel failed: %d %s", rec.Code, rec.Body.String())
	}
}

func TestOrgSnapshotExportRBACAndZeroSecretLeak(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)
	viewerTok := createOrgViewerTokenForTest(t, h, adminTok, orgAID, "viewer-snap@alpha.local")
	projSlug, envID := getDefaultProjectAndEnvForOrg(t, h, adminTok, orgAID)

	if _, err := srv.Vault.SetSecret(context.Background(), orgAID, "org", orgAID, "API_MASTER", "SUPER_SECRET_V20"); err != nil {
		t.Fatalf("SetSecret failed: %v", err)
	}
	_, _ = createStackFixtureForTest(t, h, adminTok, envID, "local-node", projSlug, "snap-app", "ENV_KEY=DOT_ENV_SECRET_V20\n")

	chBody, _ := json.Marshal(map[string]string{
		"org_id":     orgAID,
		"kind":       "webhook",
		"name":       "AlertSnap",
		"target_url": "https://hooks.example.com/webhook-secret-token-v20",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/notifications", bytes.NewReader(chBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("add channel failed: %d %s", rec.Code, rec.Body.String())
	}

	// Viewer & cross-org User B denied (403)
	for _, tok := range []string{viewerTok, userBTok} {
		req = httptest.NewRequest(http.MethodGet, "/api/v1/orgs/"+orgAID+"/snapshot", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 on org snapshot for restricted token, got %d", rec.Code)
		}
	}

	// Admin export succeeds & contains ZERO secret values
	req = httptest.NewRequest(http.MethodGet, "/api/v1/orgs/"+orgAID+"/snapshot", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/orgs/{id}/snapshot failed: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Header().Get("Content-Disposition"), "seaport-org-") {
		t.Fatalf("expected Content-Disposition seaport-org-*, got %q", rec.Header().Get("Content-Disposition"))
	}
	body := rec.Body.String()
	for _, secret := range []string{"SUPER_SECRET_V20", "DOT_ENV_SECRET_V20", "webhook-secret-token-v20"} {
		if strings.Contains(body, secret) {
			t.Fatalf("org snapshot leaked secret material %q!", secret)
		}
	}
	if !strings.Contains(body, `"version":"2.0.0"`) || !strings.Contains(body, `"API_MASTER"`) || !strings.Contains(body, `"snap-app"`) {
		t.Fatalf("expected version 2.0.0, API_MASTER key metadata, and snap-app stack in snapshot, got: %s", body)
	}
}
