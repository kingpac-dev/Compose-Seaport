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
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/queue"
)

func TestSecurityHeadersAndLoginRateLimit(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	_, _, _ = setupTwoOrgsForV12(t, h)

	// Verify OWASP security headers and v1.5.0 version on /api/v1/health
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/health failed: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"version":"1.`) && !strings.Contains(rec.Body.String(), `"version":"2.`) {
		t.Fatalf("expected semver version in /api/v1/health, got %s", rec.Body.String())
	}
	for hdr, want := range map[string]string{
		"X-Content-Type-Options":    "nosniff",
		"X-Frame-Options":           "DENY",
		"Referrer-Policy":           "strict-origin-when-cross-origin",
		"Cross-Origin-Opener-Policy": "same-origin",
	} {
		if got := rec.Header().Get(hdr); got != want {
			t.Fatalf("header %s = %q, want %q", hdr, got, want)
		}
	}

	// Trigger 10 failed logins from same IP + email, then assert 11th returns 429 + Retry-After
	badCreds := `{"email":"admin@seaport.local","password":"WrongPassword!"}`
	for i := 0; i < 10; i++ {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(badCreds))
		r.RemoteAddr = "203.0.113.5:12345"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d expected 401, got %d", i+1, w.Code)
		}
	}
	blockedReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(badCreds))
	blockedReq.RemoteAddr = "203.0.113.5:12345"
	blockedRec := httptest.NewRecorder()
	h.ServeHTTP(blockedRec, blockedReq)
	if blockedRec.Code != http.StatusTooManyRequests || blockedRec.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 429 Too Many Requests with Retry-After on 11th failure, got %d (Retry-After=%q)",
			blockedRec.Code, blockedRec.Header().Get("Retry-After"))
	}

	// Unrelated IP is not affected by another IP's rate limit
	otherReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(`{"email":"admin@seaport.local","password":"StrongPassword123!"}`))
	otherReq.RemoteAddr = "203.0.113.99:45678"
	otherRec := httptest.NewRecorder()
	h.ServeHTTP(otherRec, otherReq)
	if otherRec.Code != http.StatusOK {
		t.Fatalf("unrelated IP login expected 200, got %d %s", otherRec.Code, otherRec.Body.String())
	}
}

func TestCustomTemplatesCRUDValidationAndIsolation(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)

	// Non-superadmin User B attempting unsafe host bind mount must be rejected (403)
	// First check Org B ID for User B
	req := httptest.NewRequest(http.MethodGet, "/api/v1/orgs", nil)
	req.Header.Set("Authorization", "Bearer "+userBTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var orgBs []struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &orgBs)
	orgBID := orgBs[0].ID

	unsafeBody, _ := json.Marshal(map[string]any{
		"org_id":       orgBID,
		"name":         "Evil Host Mount",
		"compose_yaml": "services:\n  bad:\n    image: alpine:3.20\n    volumes:\n      - /etc:/host-etc\n",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/templates/custom", bytes.NewReader(unsafeBody))
	req.Header.Set("Authorization", "Bearer "+userBTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unsafe bind mount in custom template, got %d %s", rec.Code, rec.Body.String())
	}

	// Admin creates valid Org A blueprint with ${APP_PORT:-8080}
	tplBody, _ := json.Marshal(map[string]any{
		"org_id":       orgAID,
		"name":         "Internal Portal",
		"category":     "Enterprise",
		"description":  "Company wiki blueprint",
		"compose_yaml": "services:\n  web:\n    image: nginx:1.27-alpine\n    environment:\n      PORT: \"${APP_PORT:-8080}\"\n      SECRET_KEY: \"${SECRET_KEY}\"\n",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/templates/custom", bytes.NewReader(tplBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create custom template failed: %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		ID        string `json:"id"`
		Variables []struct {
			Name    string `json:"name"`
			Default string `json:"default"`
		} `json:"variables"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if len(created.Variables) != 2 || created.Variables[0].Name != "APP_PORT" || created.Variables[0].Default != "8080" {
		t.Fatalf("expected auto-extracted APP_PORT=8080 & SECRET_KEY, got %+v", created.Variables)
	}

	// List persists custom template
	req = httptest.NewRequest(http.MethodGet, "/api/v1/templates/custom?org_id="+orgAID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Internal Portal") {
		t.Fatalf("list custom templates unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// CWE-639 cross-org rejection for User B
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/templates/custom?org_id=" + orgAID},
		{http.MethodDelete, "/api/v1/templates/custom/" + created.ID},
	} {
		req = httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("Authorization", "Bearer "+userBTok)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("CWE-639 violation %s %s expected 403, got %d", tc.method, tc.path, rec.Code)
		}
	}

	// Delete cleanly by owner
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/templates/custom/"+created.ID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete custom template failed: %d %s", rec.Code, rec.Body.String())
	}
}

func TestJobRetryAndBackupRestorePlan(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)

	// Locate Org A env and create a stack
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

	stackBody, _ := json.Marshal(map[string]any{
		"env_id": envs[0].ID, "node_id": "local-node", "project_slug": "default", "name": "dr-stack",
		"proxy_driver": "caddy", "rollout_strategy": "zero_downtime",
		"files": map[string]string{"compose_filename": "compose.yaml", "compose_yaml": "services:\n  db:\n    image: postgres:16\n"},
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks", bytes.NewReader(stackBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var st struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &st)

	// Enqueue a job and cancel it so retry is eligible
	job, err := srv.Queue.Enqueue(context.Background(), queue.EnqueueRequest{
		ServerPartition: "local-node",
		ServiceFIFOKey:  "local-node:stack:" + st.ID,
		JobType:         "stack_action",
		Payload:         map[string]string{"stack_id": st.ID, "action": "pull"},
	})
	if err != nil {
		t.Fatalf("enqueue job failed: %v", err)
	}
	if err := srv.Queue.Cancel(context.Background(), job.ID); err != nil {
		t.Fatalf("cancel job failed: %v", err)
	}

	// Cross-org retry rejected (403)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/jobs/"+job.ID+"/retry", nil)
	req.Header.Set("Authorization", "Bearer "+userBTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 cross-org job retry, got %d", rec.Code)
	}

	// Admin retries cancelled job -> 201 queued job
	req = httptest.NewRequest(http.MethodPost, "/api/v1/jobs/"+job.ID+"/retry", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/jobs/{id}/retry failed: %d %s", rec.Code, rec.Body.String())
	}
	var retriedJob struct {
		ID    string `json:"id"`
		State string `json:"state"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &retriedJob)
	if retriedJob.ID == "" || retriedJob.ID == job.ID || retriedJob.State != "queued" {
		t.Fatalf("unexpected retried job: %+v", retriedJob)
	}

	// Retrying an active queued job is rejected with 400
	req = httptest.NewRequest(http.MethodPost, "/api/v1/jobs/"+retriedJob.ID+"/retry", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 retrying already-queued job, got %d", rec.Code)
	}

	// Backup config & synthetic run -> restore plan
	cfgBody, _ := json.Marshal(map[string]any{
		"stack_id": st.ID, "schedule_cron": "0 3 * * *",
		"s3_endpoint": "https://s3.example.com", "s3_bucket": "dr-bucket",
		"retention_days": 30, "db_type": "postgres", "db_service": "dr-pg-1",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/backups/configs", bytes.NewReader(cfgBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create backup config failed: %d %s", rec.Code, rec.Body.String())
	}
	var cfgResp struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &cfgResp)

	runID := db.NewID()
	if _, err := srv.Store.Exec(context.Background(),
		`INSERT INTO backup_runs (id, config_id, kind, status, snapshot_id, message, created_at) VALUES (?, ?, 'manual', 'success', '4f3c2a1b9d8e7f60', 'ok', ?)`,
		runID, cfgResp.ID, db.NowMillis(),
	); err != nil {
		t.Fatalf("insert backup run failed: %v", err)
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/backups/runs/"+runID+"/restore-plan", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET restore-plan failed: %d %s", rec.Code, rec.Body.String())
	}
	planText := rec.Body.String()
	for _, want := range []string{"restic -r s3:https://s3.example.com/dr-bucket restore 4f3c2a1b9d8e7f60", "pg_restore", "dr-pg-1", "/tmp/seaport-restore-dr-stack"} {
		if !strings.Contains(planText, want) {
			t.Fatalf("expected restore-plan to contain %q, got: %s", want, planText)
		}
	}

	// Cross-org restore-plan rejected (403)
	req = httptest.NewRequest(http.MethodGet, "/api/v1/backups/runs/"+runID+"/restore-plan", nil)
	req.Header.Set("Authorization", "Bearer "+userBTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("CWE-639 expected 403 for cross-org restore-plan, got %d", rec.Code)
	}
}
