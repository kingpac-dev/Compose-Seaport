package api_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/auth"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/diagnostics"
)

func setupTwoOrgsForV12(t *testing.T, h http.Handler) (adminTok, orgAID, userBTok string) {
	t.Helper()

	setupBody, _ := json.Marshal(auth.SetupRequest{
		Email:    "admin@seaport.local",
		Password: "StrongPassword123!",
		OrgName:  "Org Alpha",
	})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/setup/complete", bytes.NewReader(setupBody)))
	if rec.Code != http.StatusCreated {
		t.Fatalf("setup/complete failed: %d %s", rec.Code, rec.Body.String())
	}
	var setupResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &setupResp)
	adminTok = setupResp.Token

	req := httptest.NewRequest(http.MethodGet, "/api/v1/orgs", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var orgs []struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &orgs)
	orgAID = orgs[0].ID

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
	if rec.Code != http.StatusCreated {
		t.Fatalf("create userb failed: %d %s", rec.Code, rec.Body.String())
	}

	loginBBody, _ := json.Marshal(map[string]string{"email": "userb@beta.local", "password": "BetaPassword123!"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(loginBBody)))
	var loginBResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &loginBResp)
	userBTok = loginBResp.Token
	return adminTok, orgAID, userBTok
}

func TestDeterministicDiagnosticsAndLLMFallback(t *testing.T) {
	composeSample := "services:\n  api:\n    image: nginx:latest\n    ports:\n      - \"8080:80\"\n"
	logsSample := "ERROR container killed OOMKilled exit code 137\nlisten tcp4 :8080: bind: address already in use\nmanifest unknown: manifest unknown"
	report := diagnostics.AnalyzeDeterministic(composeSample, logsSample)
	if len(report.Findings) < 4 {
		t.Fatalf("expected deterministic analyzer to detect >=4 findings, got %d: %+v", len(report.Findings), report.Findings)
	}

	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, _, _ := setupTwoOrgsForV12(t, h)

	const leakedSecret = "super-secret-vault-token-12345"
	var failLLM atomic.Bool
	var seenPrompt atomic.Value
	seenPrompt.Store("")

	mockOllama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/generate" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		seenPrompt.Store(string(raw))
		if failLLM.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("model overloaded"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"response":"Root cause: container hit OOM (exit 137) and port 8080 conflict."}`))
	}))
	defer mockOllama.Close()

	// Seal secret in AI settings via Superadmin so Vault Redactor also registers it.
	aiBody, _ := json.Marshal(map[string]any{
		"enabled":  true,
		"provider": "ollama",
		"base_url": mockOllama.URL,
		"model":    "llama3.2",
		"api_key":  leakedSecret,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/settings/ai", bytes.NewReader(aiBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("save ai settings failed: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), leakedSecret) {
		t.Fatalf("AI settings response leaked api_key")
	}

	// Send compose + logs containing the Vault secret -> must be redacted BEFORE Ollama sees it.
	diagReqBody, _ := json.Marshal(map[string]any{
		"compose_yaml": composeSample + "    environment:\n      - API_TOKEN=" + leakedSecret + "\n",
		"logs_text":    logsSample + "\nAUTH=" + leakedSecret + "\n",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/diagnostics/analyze", bytes.NewReader(diagReqBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("diagnostics analyze failed: %d %s", rec.Code, rec.Body.String())
	}

	var apiReport diagnostics.Report
	if err := json.Unmarshal(rec.Body.Bytes(), &apiReport); err != nil {
		t.Fatalf("unmarshal report: %v", err)
	}
	if apiReport.Engine != "deterministic+llm" || apiReport.LLMAnalysis == "" {
		t.Fatalf("expected deterministic+ollama analysis, got %+v", apiReport)
	}
	promptSent, _ := seenPrompt.Load().(string)
	if strings.Contains(promptSent, leakedSecret) {
		t.Fatalf("Vault secret leaked into outbound LLM prompt: %s", promptSent)
	}

	// Verify graceful fallback when Ollama fails.
	failLLM.Store(true)
	req = httptest.NewRequest(http.MethodPost, "/api/v1/diagnostics/analyze", bytes.NewReader(diagReqBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 graceful fallback when LLM errors, got %d: %s", rec.Code, rec.Body.String())
	}
	var fallbackReport diagnostics.Report
	_ = json.Unmarshal(rec.Body.Bytes(), &fallbackReport)
	if len(fallbackReport.Findings) < 4 || fallbackReport.LLMError == "" {
		t.Fatalf("expected deterministic findings + llm_error fallback, got %+v", fallbackReport)
	}
}

func TestDirectKubernetesAPIAndPortainerK8sEndpoints(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)

	var deletedPod atomic.Bool
	mockK8s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/namespaces":
			_, _ = w.Write([]byte(`{"items":[{"metadata":{"name":"prod","uid":"ns-1","creationTimestamp":"2026-12-15T00:00:00Z"},"status":{"phase":"Active"}}]}`))
		case r.Method == http.MethodGet && (r.URL.Path == "/api/v1/pods" || r.URL.Path == "/api/v1/namespaces/prod/pods"):
			_, _ = w.Write([]byte(`{"items":[{"metadata":{"name":"web-0","namespace":"prod","uid":"pod-1"},"spec":{"nodeName":"k3s-1"},"status":{"phase":"Running","podIP":"10.42.0.5","containerStatuses":[{"ready":true,"restartCount":1}]}}]}`))
		case r.Method == http.MethodGet && (r.URL.Path == "/apis/apps/v1/deployments" || r.URL.Path == "/apis/apps/v1/namespaces/prod/deployments"):
			_, _ = w.Write([]byte(`{"items":[{"metadata":{"name":"web","namespace":"prod"},"spec":{"replicas":2,"template":{"spec":{"containers":[{"image":"nginx:1.27"}]}}},"status":{"readyReplicas":2,"availableReplicas":2}}]}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/namespaces/prod/pods/web-0/log":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("2026-12-15 INFO pod web-0 ready\n"))
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v1/namespaces/prod/pods/web-0":
			deletedPod.Store(true)
			_, _ = w.Write([]byte(`{"status":"Success"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockK8s.Close()

	epBody, _ := json.Marshal(map[string]any{
		"org_id":          orgAID,
		"name":            "k3s-direct",
		"env_type":        "kubernetes",
		"connect_mode":    "kubernetes_api",
		"url":             mockK8s.URL,
		"tls_enabled":     true,
		"tls_skip_verify": true,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/endpoints", bytes.NewReader(epBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create kubernetes endpoint failed: %d %s", rec.Code, rec.Body.String())
	}
	var epResp struct {
		Endpoint struct {
			ID string `json:"id"`
		} `json:"endpoint"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &epResp)
	epID := epResp.Endpoint.ID

	for _, tc := range []struct {
		path   string
		needle string
	}{
		{"/api/v1/endpoints/" + epID + "/k8s/namespaces", `"name":"prod"`},
		{"/api/v1/endpoints/" + epID + "/k8s/pods?namespace=prod", `"name":"web-0"`},
		{"/api/v1/endpoints/" + epID + "/k8s/deployments?namespace=prod", `"nginx:1.27"`},
		{"/api/v1/endpoints/" + epID + "/k8s/pods/prod/web-0/logs?tail=50", `pod web-0 ready`},
	} {
		req = httptest.NewRequest(http.MethodGet, tc.path, nil)
		req.Header.Set("Authorization", "Bearer "+adminTok)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), tc.needle) {
			t.Fatalf("GET %s unexpected: %d %s", tc.path, rec.Code, rec.Body.String())
		}
	}

	// Delete pod
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/endpoints/"+epID+"/k8s/pods/prod/web-0", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !deletedPod.Load() {
		t.Fatalf("DELETE k8s pod failed: %d %s", rec.Code, rec.Body.String())
	}

	// CWE-639 cross-org rejection for User B
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/endpoints/" + epID + "/k8s/namespaces"},
		{http.MethodGet, "/api/v1/endpoints/" + epID + "/k8s/pods"},
		{http.MethodGet, "/api/v1/endpoints/" + epID + "/k8s/deployments"},
		{http.MethodGet, "/api/v1/endpoints/" + epID + "/k8s/pods/prod/web-0/logs"},
		{http.MethodDelete, "/api/v1/endpoints/" + epID + "/k8s/pods/prod/web-0"},
	} {
		req = httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("Authorization", "Bearer "+userBTok)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("CWE-639 violation %s %s expected 403, got %d", tc.method, tc.path, rec.Code)
		}
	}
}

func TestAISettingsPersistenceAndHostAuditEventsAPI(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, _, userBTok := setupTwoOrgsForV12(t, h)

	// Non-superadmin User B must be denied GET/POST /api/v1/settings/ai
	req := httptest.NewRequest(http.MethodGet, "/api/v1/settings/ai", nil)
	req.Header.Set("Authorization", "Bearer "+userBTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-superadmin GET /api/v1/settings/ai, got %d", rec.Code)
	}

	aiPayload := `{"enabled":true,"provider":"openai_compatible","base_url":"https://api.openai.com/v1","model":"gpt-4o-mini","api_key":"sk-test-vault-999"}`
	req = httptest.NewRequest(http.MethodPost, "/api/v1/settings/ai", strings.NewReader(aiPayload))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/settings/ai failed: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/settings/ai", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"has_api_key":true`) || strings.Contains(rec.Body.String(), "sk-test-vault-999") {
		t.Fatalf("GET /api/v1/settings/ai unexpected or leaked secret: %d %s", rec.Code, rec.Body.String())
	}

	// Host audit & events endpoints always return structured JSON safely even without a local Docker socket.
	for _, path := range []string{"/api/v1/resources/events?minutes=60", "/api/v1/resources/host-audit"} {
		req = httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+adminTok)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s expected 200, got %d: %s", path, rec.Code, rec.Body.String())
		}
	}

	// Path traversal filename in container archive upload must be rejected with 400 Bad Request.
	for _, badName := range []string{"../evil", "sub/file.txt", ".."} {
		body, _ := json.Marshal(map[string]string{"dir": "/etc", "filename": badName, "content": "x"})
		req = httptest.NewRequest(http.MethodPost, "/api/v1/resources/containers/test-ctr/files", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+adminTok)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("filename %q expected 400, got %d: %s", badName, rec.Code, rec.Body.String())
		}
	}
}
