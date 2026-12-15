package api_test

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

func TestAPITokensScopesMetricsAndRevocation(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)

	mint := func(name, scope string) (id, raw string) {
		body, _ := json.Marshal(map[string]any{"name": name, "scope": scope, "expires_in_days": 30})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/tokens", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+adminTok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("mint %s token failed: %d %s", scope, rec.Code, rec.Body.String())
		}
		var out struct {
			Token     string `json:"token"`
			TokenInfo struct {
				ID string `json:"id"`
			} `json:"token_info"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if !strings.HasPrefix(out.Token, "spt_pat_") {
			t.Fatalf("expected spt_pat_ prefix, got %q", out.Token)
		}
		return out.TokenInfo.ID, out.Token
	}

	metricsID, metricsPAT := mint("prom-scraper", "metrics_only")
	_, readPAT := mint("iac-reader", "read_only")

	// List tokens never exposes raw tokens or hashes
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tokens", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), metricsPAT) || strings.Contains(rec.Body.String(), readPAT) {
		t.Fatalf("GET /api/v1/tokens unexpected or leaked plaintext token: %d %s", rec.Code, rec.Body.String())
	}

	// metrics_only allows GET /api/v1/metrics but denies GET /api/v1/stacks
	req = httptest.NewRequest(http.MethodGet, "/api/v1/metrics", nil)
	req.Header.Set("Authorization", "Bearer "+metricsPAT)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "seaport_nodes_total") {
		t.Fatalf("metrics_only PAT failed on /api/v1/metrics: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/stacks?org_id="+orgAID, nil)
	req.Header.Set("Authorization", "Bearer "+metricsPAT)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("metrics_only PAT expected 403 on /api/v1/stacks, got %d", rec.Code)
	}

	// read_only allows GET /api/v1/stacks but denies mutating POST
	req = httptest.NewRequest(http.MethodGet, "/api/v1/stacks?org_id="+orgAID, nil)
	req.Header.Set("Authorization", "Bearer "+readPAT)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("read_only PAT failed GET /api/v1/stacks: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/orgs", strings.NewReader(`{"name":"X","slug":"x"}`))
	req.Header.Set("Authorization", "Bearer "+readPAT)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("read_only PAT expected 403 on POST /api/v1/orgs, got %d", rec.Code)
	}

	// User B cannot revoke Admin's token
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/tokens/"+metricsID, nil)
	req.Header.Set("Authorization", "Bearer "+userBTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 when User B tries revoking Admin token, got %d", rec.Code)
	}

	// Admin revokes metrics token -> reuse immediately returns 401
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/tokens/"+metricsID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("revoke token failed: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/metrics", nil)
	req.Header.Set("Authorization", "Bearer "+metricsPAT)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("revoked PAT expected 401, got %d", rec.Code)
	}
}

func TestStackRevisionHistoryEncryptedEnvAndRestore(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)

	// Locate Org A default environment ID
	req := httptest.NewRequest(http.MethodGet, "/api/v1/projects?org_id="+orgAID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var projects []struct {
		ID string `json:"id"`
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

	const envSecretV1 = "rev1-secret-999"
	const envSecretV2 = "rev2-secret-888"

	// Save revision #1
	createBody, _ := json.Marshal(map[string]any{
		"env_id":           envs[0].ID,
		"node_id":          "local-node",
		"project_slug":     "default",
		"name":             "rev-demo",
		"proxy_driver":     "caddy",
		"rollout_strategy": "zero_downtime",
		"files": map[string]string{
			"compose_filename": "compose.yaml",
			"compose_yaml":     "services:\n  web:\n    image: nginx:1.27-alpine\n",
			"dot_env":          "DB_PASS=" + envSecretV1 + "\n",
		},
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks", bytes.NewReader(createBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create stack failed: %d %s", rec.Code, rec.Body.String())
	}
	var st struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &st)

	// Update -> revision #2
	updBody, _ := json.Marshal(map[string]any{
		"files": map[string]string{
			"compose_filename": "compose.yaml",
			"compose_yaml":     "services:\n  web:\n    image: nginx:1.28-alpine\n",
			"dot_env":          "DB_PASS=" + envSecretV2 + "\n",
		},
	})
	req = httptest.NewRequest(http.MethodPut, "/api/v1/stacks/"+st.ID, bytes.NewReader(updBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("update stack failed: %d %s", rec.Code, rec.Body.String())
	}

	// List revisions -> 2 items, must NOT leak plaintext .env secrets
	req = httptest.NewRequest(http.MethodGet, "/api/v1/stacks/"+st.ID+"/revisions", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("list revisions failed: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), envSecretV1) || strings.Contains(rec.Body.String(), envSecretV2) {
		t.Fatalf("revisions endpoint leaked plaintext .env secrets!")
	}
	var revs []struct {
		ID          string `json:"id"`
		RevisionNum int    `json:"revision_num"`
		HasDotEnv   bool   `json:"has_dot_env"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &revs)
	if len(revs) != 2 || revs[1].RevisionNum != 1 || !revs[1].HasDotEnv {
		t.Fatalf("unexpected revisions list: %+v", revs)
	}
	rev1ID := revs[1].ID

	// Verify DB dot_env_sealed is encrypted (not plaintext)
	var sealed string
	if err := srv.Store.QueryRow(context.Background(), `SELECT dot_env_sealed FROM stack_revisions WHERE id = ?`, rev1ID).Scan(&sealed); err != nil {
		t.Fatalf("query dot_env_sealed failed: %v", err)
	}
	if sealed == "" || strings.Contains(sealed, envSecretV1) {
		t.Fatalf("expected encrypted dot_env_sealed in DB, got %q", sealed)
	}

	// CWE-639 cross-org rejection for User B
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/stacks/" + st.ID + "/revisions"},
		{http.MethodPost, "/api/v1/stacks/" + st.ID + "/revisions/" + rev1ID + "/restore"},
	} {
		req = httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("Authorization", "Bearer "+userBTok)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("CWE-639 violation %s %s expected 403, got %d", tc.method, tc.path, rec.Code)
		}
	}

	// Restore revision #1
	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks/"+st.ID+"/revisions/"+rev1ID+"/restore", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"restored_num":1`) {
		t.Fatalf("restore revision failed: %d %s", rec.Code, rec.Body.String())
	}

	// Verify disk files match revision #1 cleanly
	req = httptest.NewRequest(http.MethodGet, "/api/v1/stacks/"+st.ID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "nginx:1.27-alpine") || !strings.Contains(rec.Body.String(), envSecretV1) {
		t.Fatalf("expected disk files restored to rev #1, got: %s", rec.Body.String())
	}
}

func TestPasswordChangeUserDeleteNotificationPingAndAuditCSV(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)

	// User B changes own password
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/change-password", strings.NewReader(`{"current_password":"BetaPassword123!","new_password":"NewBetaPassword456!"}`))
	req.Header.Set("Authorization", "Bearer "+userBTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("change-password failed: %d %s", rec.Code, rec.Body.String())
	}

	// Old password fails, new password succeeds
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"email":"userb@beta.local","password":"BetaPassword123!"}`)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected old password rejected with 401, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"email":"userb@beta.local","password":"NewBetaPassword456!"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected new password login 200, got %d %s", rec.Code, rec.Body.String())
	}

	// Fetch users list -> self-delete blocked 400, delete userB allowed 200
	req = httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var uResp struct {
		Users []struct {
			ID           string `json:"id"`
			Email        string `json:"email"`
			IsSuperAdmin bool   `json:"is_superadmin"`
		} `json:"users"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &uResp)
	var adminID, userBID string
	for _, u := range uResp.Users {
		if u.IsSuperAdmin {
			adminID = u.ID
		} else if u.Email == "userb@beta.local" {
			userBID = u.ID
		}
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/users/"+adminID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected self-delete blocked 400, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/users/"+userBID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete secondary user failed: %d %s", rec.Code, rec.Body.String())
	}

	// Notification channel Test Ping
	var gotPing atomic.Bool
	mockWebhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "Compose Seaport Alert Test") {
			gotPing.Store(true)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer mockWebhook.Close()

	chBody, _ := json.Marshal(map[string]any{
		"org_id": orgAID, "kind": "slack", "name": "Ops Test", "target_url": mockWebhook.URL,
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/notifications", bytes.NewReader(chBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var chResp struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &chResp)

	req = httptest.NewRequest(http.MethodPost, "/api/v1/notifications/"+chResp.ID+"/test?org_id="+orgAID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !gotPing.Load() {
		t.Fatalf("notification test ping failed: code=%d gotPing=%v body=%s", rec.Code, gotPing.Load(), rec.Body.String())
	}

	// Audit CSV formula-injection neutralization
	_ = srv.Audit.Record(context.Background(), types.AuditLog{
		ID: db.NewID(), OrgID: orgAID, ActorUserID: adminID, ActorEmail: "admin@seaport.local",
		Action: "csv.probe", ResourceType: "test", ResourceID: "1", DiffText: "=CMD|' /C calc'!A0", CreatedAt: db.NowMillis(),
	})
	req = httptest.NewRequest(http.MethodGet, "/api/v1/audit?org_id="+orgAID+"&action=csv.probe&format=csv", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("audit CSV export failed: %d %s", rec.Code, rec.Body.String())
	}
	rows, err := csv.NewReader(strings.NewReader(rec.Body.String())).ReadAll()
	if err != nil || len(rows) < 2 {
		t.Fatalf("parse audit CSV failed: %v rows=%d", err, len(rows))
	}
	if rows[1][7] != "'=CMD|' /C calc'!A0" {
		t.Fatalf("expected CSV formula prefix neutralization, got %q", rows[1][7])
	}
}
