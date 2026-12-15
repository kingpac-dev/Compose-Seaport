package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/finops"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

func TestFinOpsTelemetryHistoryRightSizingAndMetrics(t *testing.T) {
	// Unit-verify FinOps analyzer classifications first.
	scaleUpRep := finops.AnalyzeNode("n-hot", "hot-node", []finops.Sample{
		{SampledAt: 1, MemoryActual: 1024 << 20, ShmemRatioPct: 30.0, CFSThrottlePct: 8.5},
	}, 30)
	if scaleUpRep.Status != "scale_up" || scaleUpRep.SuggestedMemLimitMB < 512 {
		t.Fatalf("expected scale_up recommendation, got %+v", scaleUpRep)
	}

	downsizeRep := finops.AnalyzeNode("n-idle", "idle-node", []finops.Sample{
		{SampledAt: 1, MemoryActual: 96 << 20, ShmemRatioPct: 2.0, CFSThrottlePct: 0.1},
		{SampledAt: 2, MemoryActual: 120 << 20, ShmemRatioPct: 2.5, CFSThrottlePct: 0.2},
	}, 30)
	if downsizeRep.Status != "downsize" || downsizeRep.EstimatedMonthlySavingsUSD <= 0 {
		t.Fatalf("expected downsize recommendation with savings, got %+v", downsizeRep)
	}

	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)

	// Create viewer in Org A to verify /api/v1/metrics denies viewers.
	viewerBody, _ := json.Marshal(map[string]string{
		"email":        "viewer@alpha.local",
		"display_name": "Viewer Alpha",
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
	loginVBody, _ := json.Marshal(map[string]string{"email": "viewer@alpha.local", "password": "ViewerPass123!"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(loginVBody)))
	var loginVResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &loginVResp)
	viewerTok := loginVResp.Token

	ctx := context.Background()
	nodeID := "node-finops-alpha"
	if err := srv.Store.UpsertNode(ctx, &types.Node{
		ID: nodeID, OrgID: orgAID, Name: "finops-node-1", Role: "runtime", Status: "online", LastSeenAt: db.NowMillis(),
	}); err != nil {
		t.Fatalf("upsert node failed: %v", err)
	}
	now := db.NowMillis()
	for i := 0; i < 3; i++ {
		_, err := srv.Store.Exec(ctx,
			`INSERT INTO telemetry_samples (id, org_id, node_id, sampled_at, memory_current, memory_actual, memory_shmem, shmem_ratio_pct, cfs_throttle_pct, disk_free_bytes, disk_total_bytes)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			db.NewID(), orgAID, nodeID, now-int64(3-i)*60000,
			int64(140<<20), int64((100+i*10)<<20), int64(4<<20), 3.2, 0.4, int64(20<<30), int64(40<<30),
		)
		if err != nil {
			t.Fatalf("insert sample failed: %v", err)
		}
	}

	// Telemetry history endpoint
	req = httptest.NewRequest(http.MethodGet, "/api/v1/nodes/"+nodeID+"/telemetry/history?days=30", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"downsize"`) {
		t.Fatalf("telemetry/history unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// FinOps recommendations endpoint
	req = httptest.NewRequest(http.MethodGet, "/api/v1/finops/recommendations?org_id="+orgAID+"&days=30", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "finops-node-1") {
		t.Fatalf("finops/recommendations unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// CWE-639 cross-org rejection for User B
	for _, path := range []string{
		"/api/v1/nodes/" + nodeID + "/telemetry/history?days=30",
		"/api/v1/finops/recommendations?org_id=" + orgAID,
	} {
		req = httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+userBTok)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("CWE-639 expected 403 for %s, got %d", path, rec.Code)
		}
	}

	// Viewer rejected from /api/v1/metrics
	req = httptest.NewRequest(http.MethodGet, "/api/v1/metrics", nil)
	req.Header.Set("Authorization", "Bearer "+viewerTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for viewer GET /api/v1/metrics, got %d", rec.Code)
	}

	// Superadmin Prometheus exposition output
	req = httptest.NewRequest(http.MethodGet, "/api/v1/metrics", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/metrics failed: %d %s", rec.Code, rec.Body.String())
	}
	metricsText := rec.Body.String()
	for _, needle := range []string{"seaport_nodes_total", "seaport_nodes_online", "seaport_node_memory_actual_bytes", "finops-node-1"} {
		if !strings.Contains(metricsText, needle) {
			t.Fatalf("expected Prometheus metric %q in output:\n%s", needle, metricsText)
		}
	}
}

func TestProxyGeoFailoverPersistenceAndK8sScale(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)

	// Fetch Org A default environment ID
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

	// Create stack in Org A
	stackBody, _ := json.Marshal(map[string]any{
		"env_id":           envs[0].ID,
		"node_id":          "local-node",
		"project_slug":     "default",
		"name":             "edge-app",
		"proxy_driver":     "caddy",
		"rollout_strategy": "zero_downtime",
		"files": map[string]string{
			"compose_filename": "compose.yaml",
			"compose_yaml":     "services:\n  web:\n    image: nginx:1.27-alpine\n",
			"dot_env":          "",
		},
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks", bytes.NewReader(stackBody))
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

	// Apply geo-failover proxy route
	routeBody, _ := json.Marshal(map[string]any{
		"stack_id":            st.ID,
		"domains":             []string{"edge.example.com"},
		"upstream_addrs":      []string{"10.0.1.5:8080"},
		"enable_tls":          true,
		"challenge_type":      "http-01",
		"geo_region":          "ap-southeast-1",
		"lb_policy":           "first",
		"health_path":         "/healthz",
		"health_interval_sec": 10,
		"failover_addrs":      []string{"10.0.2.5:8080"},
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/proxy/routes", bytes.NewReader(routeBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/proxy/routes failed: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/proxy/routes?org_id="+orgAID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/proxy/routes failed: %d %s", rec.Code, rec.Body.String())
	}
	for _, needle := range []string{`"geo_region":"ap-southeast-1"`, `"lb_policy":"first"`, `"health_path":"/healthz"`, `10.0.2.5:8080`} {
		if !strings.Contains(rec.Body.String(), needle) {
			t.Fatalf("expected persisted proxy policy %q in: %s", needle, rec.Body.String())
		}
	}

	// K8s Deployment Scale test against mock K8s TLS API server
	var scaledReplicas atomic.Int32
	mockK8s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPatch && r.URL.Path == "/apis/apps/v1/namespaces/prod/deployments/web/scale" {
			if !strings.Contains(r.Header.Get("Content-Type"), "merge-patch+json") {
				w.WriteHeader(http.StatusUnsupportedMediaType)
				return
			}
			b, _ := io.ReadAll(r.Body)
			var p struct {
				Spec struct {
					Replicas int32 `json:"replicas"`
				} `json:"spec"`
			}
			_ = json.Unmarshal(b, &p)
			scaledReplicas.Store(p.Spec.Replicas)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":{"replicas":5}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer mockK8s.Close()

	epBody, _ := json.Marshal(map[string]any{
		"org_id": orgAID, "name": "k3s-scale", "env_type": "kubernetes", "connect_mode": "kubernetes_api",
		"url": mockK8s.URL, "tls_enabled": true, "tls_skip_verify": true,
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/endpoints", bytes.NewReader(epBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var epResp struct {
		Endpoint struct {
			ID string `json:"id"`
		} `json:"endpoint"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &epResp)
	epID := epResp.Endpoint.ID

	// Valid scale PATCH
	req = httptest.NewRequest(http.MethodPatch, "/api/v1/endpoints/"+epID+"/k8s/deployments/prod/web/scale", strings.NewReader(`{"replicas":5}`))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || scaledReplicas.Load() != 5 {
		t.Fatalf("K8s scale failed: code=%d replicas=%d body=%s", rec.Code, scaledReplicas.Load(), rec.Body.String())
	}

	// Out-of-bounds replicas rejected with 400
	req = httptest.NewRequest(http.MethodPatch, "/api/v1/endpoints/"+epID+"/k8s/deployments/prod/web/scale", strings.NewReader(`{"replicas":101}`))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for replicas=101, got %d", rec.Code)
	}

	// CWE-639 cross-org scale rejected with 403
	req = httptest.NewRequest(http.MethodPatch, "/api/v1/endpoints/"+epID+"/k8s/deployments/prod/web/scale", strings.NewReader(`{"replicas":2}`))
	req.Header.Set("Authorization", "Bearer "+userBTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 cross-org scale rejection, got %d", rec.Code)
	}
}

func TestOpenTofuHCLExportNoSecretLeakAndIsolation(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)

	// Create registry with secret that must NEVER leak in HCL export
	const regSecret = "ultra-secret-harbor-pat-777"
	regBody, _ := json.Marshal(map[string]any{
		"org_id": orgAID, "name": "Harbor Prod", "provider": "harbor",
		"url": "https://registry.example.com", "username": "robot", "password": regSecret,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/registries", bytes.NewReader(regBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create registry failed: %d %s", rec.Code, rec.Body.String())
	}

	// Create endpoint in Org A
	epBody, _ := json.Marshal(map[string]any{
		"org_id": orgAID, "name": "docker-edge-1", "env_type": "docker_standalone", "connect_mode": "seaport_agent",
	})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/endpoints", bytes.NewReader(epBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create endpoint failed: %d %s", rec.Code, rec.Body.String())
	}

	// Export HCL for Org A
	req = httptest.NewRequest(http.MethodGet, "/api/v1/iac/export?org_id="+orgAID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/iac/export failed: %d %s", rec.Code, rec.Body.String())
	}
	hcl := rec.Body.String()
	if strings.Contains(hcl, regSecret) {
		t.Fatalf("CRITICAL: registry secret leaked into exported HCL!")
	}
	for _, want := range []string{
		`resource "seaport_organization"`,
		`resource "seaport_project"`,
		`resource "seaport_environment"`,
		`resource "seaport_endpoint" "docker_edge_1"`,
		`resource "seaport_registry" "harbor_prod"`,
		`sensitive   = true`,
		`password        = var.registry_harbor_prod_token`,
	} {
		if !strings.Contains(hcl, want) {
			t.Fatalf("expected exported HCL to contain %s\nGot:\n%s", want, hcl)
		}
	}

	// CWE-639 cross-org HCL export rejected for User B
	req = httptest.NewRequest(http.MethodGet, "/api/v1/iac/export?org_id="+orgAID, nil)
	req.Header.Set("Authorization", "Bearer "+userBTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("CWE-639 expected 403 for cross-org HCL export, got %d", rec.Code)
	}
}
