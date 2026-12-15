package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

func TestVaultDEKRotationReencryptsAndPreservesPlaintext(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)

	sec1, err := srv.Vault.SetSecret(context.Background(), orgAID, "org", orgAID, "DB_PASS", "alpha-pass-111")
	if err != nil {
		t.Fatalf("SetSecret 1 failed: %v", err)
	}
	sec2, err := srv.Vault.SetSecret(context.Background(), orgAID, "org", orgAID, "API_KEY", "alpha-key-222")
	if err != nil {
		t.Fatalf("SetSecret 2 failed: %v", err)
	}

	var beforeCipher []byte
	if err := srv.Store.QueryRow(context.Background(), `SELECT ciphertext FROM secrets WHERE id = ?`, sec1.ID).Scan(&beforeCipher); err != nil {
		t.Fatal(err)
	}

	// Cross-org DEK rotation rejected (403)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/secrets/rotate-dek?org_id="+orgAID, nil)
	req.Header.Set("Authorization", "Bearer "+userBTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 cross-org rotate-dek, got %d", rec.Code)
	}

	// Rotate Org A DEK
	req = httptest.NewRequest(http.MethodPost, "/api/v1/secrets/rotate-dek?org_id="+orgAID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/secrets/rotate-dek failed: %d %s", rec.Code, rec.Body.String())
	}
	var rotResp struct {
		KeyVersion     int `json:"key_version"`
		RotatedSecrets int `json:"rotated_secrets"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &rotResp)
	if rotResp.KeyVersion != 2 || rotResp.RotatedSecrets != 2 {
		t.Fatalf("expected key_version=2 rotated_secrets=2, got %+v", rotResp)
	}

	var afterCipher []byte
	if err := srv.Store.QueryRow(context.Background(), `SELECT ciphertext FROM secrets WHERE id = ?`, sec1.ID).Scan(&afterCipher); err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(beforeCipher, afterCipher) {
		t.Fatalf("expected ciphertext to change after DEK rotation")
	}

	p1, err := srv.Vault.GetSecretDecrypted(context.Background(), sec1.ID)
	if err != nil || p1 != "alpha-pass-111" {
		t.Fatalf("decrypt sec1 after rotation failed: %q err=%v", p1, err)
	}
	p2, err := srv.Vault.GetSecretDecrypted(context.Background(), sec2.ID)
	if err != nil || p2 != "alpha-key-222" {
		t.Fatalf("decrypt sec2 after rotation failed: %q err=%v", p2, err)
	}
}

func TestNodeMaintenanceBlocksDeployAndSafeDelete(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)

	ctx := context.Background()
	targetNodeID := "node-cordon-1"
	if err := srv.Store.UpsertNode(ctx, &types.Node{
		ID: targetNodeID, OrgID: orgAID, Name: "worker-cordon", Role: "runtime", Status: "online", LastSeenAt: db.NowMillis(),
	}); err != nil {
		t.Fatalf("upsert node failed: %v", err)
	}

	// Get Org A default env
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

	stackID := db.NewID()
	if err := srv.Store.UpsertStack(ctx, &types.Stack{
		ID: stackID, EnvID: envs[0].ID, NodeID: targetNodeID, ProjectSlug: "default",
		Name: "cordon-app", DiskPath: t.TempDir(), ProxyDriver: "caddy", RolloutStrategy: "zero_downtime", Status: "saved",
	}); err != nil {
		t.Fatalf("UpsertStack failed: %v", err)
	}
	st := struct{ ID string }{ID: stackID}

	// Cross-org cordon rejected (403)
	req = httptest.NewRequest(http.MethodPut, "/api/v1/nodes/"+targetNodeID+"/maintenance", strings.NewReader(`{"maintenance":true}`))
	req.Header.Set("Authorization", "Bearer "+userBTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("CWE-639 expected 403 on maintenance toggle, got %d", rec.Code)
	}

	// Enable maintenance mode -> deploy action blocked with 409
	req = httptest.NewRequest(http.MethodPut, "/api/v1/nodes/"+targetNodeID+"/maintenance", strings.NewReader(`{"maintenance":true}`))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"maintenance"`) {
		t.Fatalf("enable maintenance failed: %d %s", rec.Code, rec.Body.String())
	}

	req = httptest.NewRequest(http.MethodPost, "/api/v1/stacks/"+st.ID+"/action", strings.NewReader(`{"action":"up"}`))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict when deploying to cordoned node, got %d %s", rec.Code, rec.Body.String())
	}

	// Cannot delete node owning stacks (409)
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/nodes/"+targetNodeID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 deleting node with stacks, got %d %s", rec.Code, rec.Body.String())
	}

	// Resume node, delete stack record, then delete node -> 200
	req = httptest.NewRequest(http.MethodPut, "/api/v1/nodes/"+targetNodeID+"/maintenance", strings.NewReader(`{"maintenance":false}`))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("resume node failed: %d %s", rec.Code, rec.Body.String())
	}

	_ = srv.Store.DeleteStackRecord(ctx, st.ID)
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/nodes/"+targetNodeID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete decommissioned node failed: %d %s", rec.Code, rec.Body.String())
	}

	// Built-in local-node cannot be deleted (400)
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/nodes/local-node", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 deleting local-node, got %d", rec.Code)
	}
}

func TestK8sServicesAndMultiDocApplyYAML(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)

	var updatedDeploy atomic.Bool
	mockK8s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && (r.URL.Path == "/api/v1/services" || r.URL.Path == "/api/v1/namespaces/prod/services"):
			_, _ = w.Write([]byte(`{"items":[{"metadata":{"name":"web-svc","namespace":"prod","creationTimestamp":"2026-12-15T00:00:00Z"},"spec":{"type":"ClusterIP","clusterIP":"10.43.10.2","ports":[{"port":80,"targetPort":8080,"protocol":"TCP"}]}}]}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/namespaces/prod/configmaps":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"kind":"ConfigMap"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/apis/apps/v1/namespaces/prod/deployments":
			// Simulate already exists -> triggers PUT update fallback
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"reason":"AlreadyExists"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/apis/apps/v1/namespaces/prod/deployments/web":
			updatedDeploy.Store(true)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"kind":"Deployment"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockK8s.Close()

	epBody, _ := json.Marshal(map[string]any{
		"org_id": orgAID, "name": "k3s-apply", "env_type": "kubernetes", "connect_mode": "kubernetes_api",
		"url": mockK8s.URL, "tls_enabled": true, "tls_skip_verify": true,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/endpoints", bytes.NewReader(epBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var epResp struct {
		Endpoint struct {
			ID string `json:"id"`
		} `json:"endpoint"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &epResp)
	epID := epResp.Endpoint.ID

	// GET K8s Services
	req = httptest.NewRequest(http.MethodGet, "/api/v1/endpoints/"+epID+"/k8s/services?namespace=prod", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var svcResp struct {
		Items []types.K8sServiceSummary `json:"items"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &svcResp)
	if rec.Code != http.StatusOK || len(svcResp.Items) != 1 || svcResp.Items[0].Name != "web-svc" || len(svcResp.Items[0].Ports) == 0 || svcResp.Items[0].Ports[0] != "80->8080/TCP" {
		t.Fatalf("GET k8s/services unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// POST Multi-Doc YAML Apply (ConfigMap created + Deployment updated via 409->PUT)
	manifest := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: app-cfg\ndata:\n  ENV: prod\n---\napiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n  namespace: prod\nspec:\n  replicas: 2\n"
	applyBody, _ := json.Marshal(map[string]string{"namespace": "prod", "manifest_yaml": manifest})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/endpoints/"+epID+"/k8s/apply", bytes.NewReader(applyBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !updatedDeploy.Load() || !strings.Contains(rec.Body.String(), `"action":"created"`) || !strings.Contains(rec.Body.String(), `"action":"updated"`) {
		t.Fatalf("POST k8s/apply failed: %d %s", rec.Code, rec.Body.String())
	}

	// Unsupported Kind rejected with 400
	badBody, _ := json.Marshal(map[string]string{"namespace": "prod", "manifest_yaml": "kind: ClusterRoleBinding\nmetadata:\n  name: admin\n"})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/endpoints/"+epID+"/k8s/apply", bytes.NewReader(badBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unsupported K8s kind, got %d %s", rec.Code, rec.Body.String())
	}

	// CWE-639 cross-org rejection for User B
	for _, tc := range []struct {
		method, path string
		body         string
	}{
		{http.MethodGet, "/api/v1/endpoints/" + epID + "/k8s/services", ""},
		{http.MethodPost, "/api/v1/endpoints/" + epID + "/k8s/apply", string(applyBody)},
	} {
		req = httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+userBTok)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("CWE-639 violation %s %s expected 403, got %d", tc.method, tc.path, rec.Code)
		}
	}
}
