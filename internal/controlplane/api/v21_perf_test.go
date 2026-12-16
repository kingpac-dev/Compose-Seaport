package api_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/auth"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

func TestV21GzipCompressionAndStreamingBypass(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, _, _ := setupTwoOrgsForV12(t, h)

	// 1. JSON endpoint with Accept-Encoding: gzip must return compressed valid JSON.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/health failed: %d %s", rec.Code, rec.Body.String())
	}
	if ce := rec.Header().Get("Content-Encoding"); ce != "gzip" {
		t.Fatalf("expected Content-Encoding: gzip on JSON endpoint, got %q", ce)
	}
	gr, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("gzip.NewReader failed: %v", err)
	}
	defer func() { _ = gr.Close() }()
	raw, err := io.ReadAll(gr)
	if err != nil {
		t.Fatalf("decompressing gzip body failed: %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatalf("invalid JSON inside gzip body: %v (%s)", err, string(raw))
	}

	// 2. Without Accept-Encoding: gzip, response must not set Content-Encoding: gzip.
	reqPlain := httptest.NewRequest(http.MethodGet, "/api/v1/health", nil)
	recPlain := httptest.NewRecorder()
	h.ServeHTTP(recPlain, reqPlain)
	if ce := recPlain.Header().Get("Content-Encoding"); ce == "gzip" {
		t.Fatalf("unexpected gzip encoding when client did not advertise gzip support")
	}

	// 3. SSE /logs path must bypass gzip even when Accept-Encoding: gzip is sent.
	reqLogs := httptest.NewRequest(http.MethodGet, "/api/v1/stacks/s1/logs", nil)
	reqLogs.Header.Set("Accept-Encoding", "gzip")
	reqLogs.Header.Set("Authorization", "Bearer "+adminTok)
	recLogs := httptest.NewRecorder()
	h.ServeHTTP(recLogs, reqLogs)
	if ce := recLogs.Header().Get("Content-Encoding"); strings.Contains(ce, "gzip") {
		t.Fatalf("expected /logs streaming endpoint to bypass gzip, got Content-Encoding=%q", ce)
	}

	// 4. WebSocket upgrade request must bypass gzip cleanly.
	reqWS := httptest.NewRequest(http.MethodGet, "/api/v1/containers/c1/terminal", nil)
	reqWS.Header.Set("Connection", "Upgrade")
	reqWS.Header.Set("Upgrade", "websocket")
	reqWS.Header.Set("Accept-Encoding", "gzip")
	reqWS.Header.Set("Authorization", "Bearer "+adminTok)
	recWS := httptest.NewRecorder()
	h.ServeHTTP(recWS, reqWS)
	if ce := recWS.Header().Get("Content-Encoding"); strings.Contains(ce, "gzip") {
		t.Fatalf("expected WebSocket upgrade endpoint to bypass gzip, got Content-Encoding=%q", ce)
	}
}

func TestV21PerformanceIndexesCreated(t *testing.T) {
	srv := newTestServer(t)

	expected := []string{
		"idx_audit_logs_org_time",
		"idx_deployments_stack_time",
		"idx_stacks_env_updated",
		"idx_role_bindings_user_org",
		"idx_backup_runs_cfg_time",
		"idx_job_queue_fifo_state",
		"idx_job_queue_created",
		"idx_proxy_routes_stack",
		"idx_git_sources_stack",
		"idx_backup_configs_stack",
		"idx_endpoints_org_group",
		"idx_endpoint_access_ep_user",
	}

	rows, err := srv.Store.SQL.QueryContext(
		context.Background(),
		"SELECT name FROM sqlite_master WHERE type='index' AND name LIKE 'idx_%'",
	)
	if err != nil {
		t.Fatalf("query sqlite_master failed: %v", err)
	}
	defer func() { _ = rows.Close() }()

	got := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan index name: %v", err)
		}
		got[name] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows error: %v", err)
	}

	for _, idxName := range expected {
		if !got[idxName] {
			t.Fatalf("expected performance index %q to exist in schema; present=%v", idxName, got)
		}
	}
}

func TestV21RBACInMemoryOrgCacheAndRevocation(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)
	orgBID := getOrgIDBySlug(t, h, userBTok, "org-beta")

	// Resolve user B via /api/v1/users so we have exact UserID + Claims.
	reqUsers := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
	reqUsers.Header.Set("Authorization", "Bearer "+adminTok)
	recUsers := httptest.NewRecorder()
	h.ServeHTTP(recUsers, reqUsers)
	if recUsers.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/users failed: %d %s", recUsers.Code, recUsers.Body.String())
	}
	var uResp struct {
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
	if err := json.Unmarshal(recUsers.Body.Bytes(), &uResp); err != nil {
		t.Fatalf("unmarshal users: %v", err)
	}
	var userBID, bindingID string
	for _, u := range uResp.Users {
		if u.Email == "userb@beta.local" {
			userBID = u.ID
			break
		}
	}
	for _, b := range uResp.Bindings {
		if b.UserID == userBID && b.OrgID == orgBID {
			bindingID = b.ID
			break
		}
	}
	if userBID == "" || bindingID == "" {
		t.Fatalf("failed to resolve userB (%q) or binding (%q)", userBID, bindingID)
	}

	claims := &auth.Claims{UserID: userBID, Email: "userb@beta.local", IsSuperAdmin: false}
	if !srv.Auth.RBAC.HasAnyOrgRole(context.Background(), claims, orgBID) {
		t.Fatalf("expected HasAnyOrgRole=true for assigned orgBID")
	}
	if srv.Auth.RBAC.HasAnyOrgRole(context.Background(), claims, orgAID) {
		t.Fatalf("expected HasAnyOrgRole=false for unassigned orgAID")
	}

	// Revoke RBAC binding over HTTP API (which triggers Reload) and check immediate eviction.
	reqDel := httptest.NewRequest(http.MethodDelete, "/api/v1/rbac/bindings/"+bindingID, nil)
	reqDel.Header.Set("Authorization", "Bearer "+adminTok)
	recDel := httptest.NewRecorder()
	h.ServeHTTP(recDel, reqDel)
	if recDel.Code != http.StatusOK && recDel.Code != http.StatusNoContent {
		t.Fatalf("DELETE /api/v1/rbac/bindings failed: %d %s", recDel.Code, recDel.Body.String())
	}
	if srv.Auth.RBAC.HasAnyOrgRole(context.Background(), claims, orgBID) {
		t.Fatalf("expected HasAnyOrgRole=false immediately after binding revocation")
	}
}

func TestV21ParallelFleetDriftSummary(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, _ := setupTwoOrgsForV12(t, h)

	// Look up default project & environment for Org Alpha.
	reqP := httptest.NewRequest(http.MethodGet, "/api/v1/projects?org_id="+orgAID, nil)
	reqP.Header.Set("Authorization", "Bearer "+adminTok)
	recP := httptest.NewRecorder()
	h.ServeHTTP(recP, reqP)
	var projects []types.Project
	_ = json.Unmarshal(recP.Body.Bytes(), &projects)
	if len(projects) == 0 {
		t.Fatalf("expected at least 1 project in Org Alpha")
	}

	reqE := httptest.NewRequest(http.MethodGet, "/api/v1/environments?project_id="+projects[0].ID, nil)
	reqE.Header.Set("Authorization", "Bearer "+adminTok)
	recE := httptest.NewRecorder()
	h.ServeHTTP(recE, reqE)
	var envs []types.Environment
	_ = json.Unmarshal(recE.Body.Bytes(), &envs)
	if len(envs) == 0 {
		t.Fatalf("expected at least 1 environment in project")
	}

	// Seed multiple stacks on local-node to exercise the bounded concurrent worker pool cleanly.
	stackNames := []string{"alpha-web", "beta-api", "gamma-worker", "delta-cache"}
	for _, name := range stackNames {
		_, _ = createStackFixtureForTest(t, h, adminTok, envs[0].ID, "local-node", projects[0].Slug, name, "")
	}

	reqD := httptest.NewRequest(http.MethodGet, "/api/v1/stacks/drift-summary?org_id="+orgAID, nil)
	reqD.Header.Set("Authorization", "Bearer "+adminTok)
	recD := httptest.NewRecorder()
	h.ServeHTTP(recD, reqD)
	if recD.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/stacks/drift-summary failed: %d %s", recD.Code, recD.Body.String())
	}
	var summary struct {
		Total       int `json:"total"`
		InSync      int `json:"in_sync"`
		Drifted     int `json:"drifted"`
		Unreachable int `json:"unreachable"`
		Items       []struct {
			StackName string `json:"stack_name"`
		} `json:"items"`
	}
	if err := json.Unmarshal(recD.Body.Bytes(), &summary); err != nil {
		t.Fatalf("decode drift-summary failed: %v", err)
	}
	if summary.Total != len(stackNames) || len(summary.Items) != len(stackNames) {
		t.Fatalf("expected deterministic %d drift items, got total=%d items=%d", len(stackNames), summary.Total, len(summary.Items))
	}
}

func TestV21PingAllEndpointsAndRBAC(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)

	// 1. Authorized org admin -> 200 OK with expected JSON summary fields.
	reqOK := httptest.NewRequest(http.MethodPost, "/api/v1/endpoints/ping-all?org_id="+orgAID, nil)
	reqOK.Header.Set("Authorization", "Bearer "+adminTok)
	recOK := httptest.NewRecorder()
	h.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/endpoints/ping-all failed: %d %s", recOK.Code, recOK.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(recOK.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal ping-all response failed: %v", err)
	}
	for _, field := range []string{"total", "online", "offline", "items"} {
		if _, ok := resp[field]; !ok {
			t.Fatalf("expected JSON field %q in ping-all response, got %v", field, resp)
		}
	}

	// 2. Cross-tenant user from Org Beta attempting ping-all on Org Alpha -> 403 Forbidden.
	reqDeny := httptest.NewRequest(http.MethodPost, "/api/v1/endpoints/ping-all?org_id="+orgAID, nil)
	reqDeny.Header.Set("Authorization", "Bearer "+userBTok)
	recDeny := httptest.NewRecorder()
	h.ServeHTTP(recDeny, reqDeny)
	if recDeny.Code != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for cross-tenant ping-all, got %d %s", recDeny.Code, recDeny.Body.String())
	}
}
