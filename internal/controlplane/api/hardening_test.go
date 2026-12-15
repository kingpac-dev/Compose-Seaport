package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/auth"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/queue"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

func getOrgIDBySlug(t *testing.T, h http.Handler, adminTok, slug string) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/orgs", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/orgs failed: %d %s", rec.Code, rec.Body.String())
	}
	var orgs []types.Organization
	_ = json.Unmarshal(rec.Body.Bytes(), &orgs)
	for _, o := range orgs {
		if o.Slug == slug {
			return o.ID
		}
	}
	t.Fatalf("org slug %q not found in %+v", slug, orgs)
	return ""
}

func TestHardeningCrossTenantNodeHijackBlocked(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	_, orgAID, userBTok := setupTwoOrgsForV12(t, h)
	orgBID := getOrgIDBySlug(t, h, userBTok, "org-beta")

	nodeA := &types.Node{
		ID:     "node-org-a-isolated",
		OrgID:  orgAID,
		Name:   "node-a",
		Role:   "runtime",
		Status: "online",
	}
	if err := srv.Store.UpsertNode(context.Background(), nodeA); err != nil {
		t.Fatalf("UpsertNode failed: %v", err)
	}

	body, _ := json.Marshal(map[string]any{
		"org_id":       orgBID,
		"name":         "hijack-ep",
		"env_type":     "docker_standalone",
		"connect_mode": "seaport_agent",
		"node_id":      nodeA.ID,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/endpoints", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+userBTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 blocking cross-tenant node hijack, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestHardeningSecondaryOrgNoAutoHostSocket(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)
	orgBID := getOrgIDBySlug(t, h, userBTok, "org-beta")

	// Primary org gets local socket endpoint seeded
	reqA := httptest.NewRequest(http.MethodGet, "/api/v1/endpoints?org_id="+orgAID, nil)
	reqA.Header.Set("Authorization", "Bearer "+adminTok)
	recA := httptest.NewRecorder()
	h.ServeHTTP(recA, reqA)
	if recA.Code != http.StatusOK {
		t.Fatalf("GET Org A endpoints failed: %d %s", recA.Code, recA.Body.String())
	}
	var epsA []types.Endpoint
	_ = json.Unmarshal(recA.Body.Bytes(), &epsA)
	if len(epsA) == 0 || epsA[0].ConnectMode != "socket" {
		t.Fatalf("expected primary org to receive local socket endpoint, got %+v", epsA)
	}

	// Secondary org MUST NOT auto-receive unix:///var/run/docker.sock
	reqB := httptest.NewRequest(http.MethodGet, "/api/v1/endpoints?org_id="+orgBID, nil)
	reqB.Header.Set("Authorization", "Bearer "+userBTok)
	recB := httptest.NewRecorder()
	h.ServeHTTP(recB, reqB)
	if recB.Code != http.StatusOK {
		t.Fatalf("GET Org B endpoints failed: %d %s", recB.Code, recB.Body.String())
	}
	var epsB []types.Endpoint
	_ = json.Unmarshal(recB.Body.Bytes(), &epsB)
	for _, ep := range epsB {
		if ep.ConnectMode == "socket" || strings.Contains(ep.URL, "docker.sock") {
			t.Fatalf("CWE-639 leak: secondary org auto-received host docker socket endpoint: %+v", ep)
		}
	}
}

func TestHardeningReadOnlyPATBlocksTerminalAndEnvExport(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, _ := setupTwoOrgsForV12(t, h)
	projSlug, envID := getDefaultProjectAndEnvForOrg(t, h, adminTok, orgAID)

	// Create stack with .env secret
	createBody, _ := json.Marshal(map[string]any{
		"env_id":       envID,
		"node_id":      "local-node",
		"project_slug": projSlug,
		"name":         "pat-export-app",
		"files": map[string]string{
			"compose_filename": "compose.yaml",
			"compose_yaml":     "services:\n  web:\n    image: nginx:alpine\n",
			"dot_env":          "SUPER_SECRET_KEY=read-only-must-never-see\n",
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/stacks", bytes.NewReader(createBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create stack failed: %d %s", rec.Code, rec.Body.String())
	}
	var st types.Stack
	_ = json.Unmarshal(rec.Body.Bytes(), &st)

	// Mint read_only PAT
	tokBody, _ := json.Marshal(map[string]any{"name": "ro-ci", "scope": "read_only", "expires_in_days": 7})
	req = httptest.NewRequest(http.MethodPost, "/api/v1/tokens", bytes.NewReader(tokBody))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create read_only PAT failed: %d %s", rec.Code, rec.Body.String())
	}
	var tokResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &tokResp)
	roPAT := tokResp.Token

	// 1. Terminal endpoint & WebSocket upgrade must be denied (403)
	termReq := httptest.NewRequest(http.MethodGet, "/api/v1/resources/containers/fake-ctr/terminal", nil)
	termReq.Header.Set("Authorization", "Bearer "+roPAT)
	termReq.Header.Set("Connection", "Upgrade")
	termReq.Header.Set("Upgrade", "websocket")
	termRec := httptest.NewRecorder()
	h.ServeHTTP(termRec, termReq)
	if termRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for read_only PAT on terminal WS, got %d %s", termRec.Code, termRec.Body.String())
	}

	// 2. Stack export with include_env=true must be denied (403)
	expSecretReq := httptest.NewRequest(http.MethodGet, "/api/v1/stacks/"+st.ID+"/export?include_env=true", nil)
	expSecretReq.Header.Set("Authorization", "Bearer "+roPAT)
	expSecretRec := httptest.NewRecorder()
	h.ServeHTTP(expSecretRec, expSecretReq)
	if expSecretRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for read_only PAT on export?include_env=true, got %d %s", expSecretRec.Code, expSecretRec.Body.String())
	}

	// 3. Stack export with include_env=false succeeds without .env secrets
	expSafeReq := httptest.NewRequest(http.MethodGet, "/api/v1/stacks/"+st.ID+"/export?include_env=false", nil)
	expSafeReq.Header.Set("Authorization", "Bearer "+roPAT)
	expSafeRec := httptest.NewRecorder()
	h.ServeHTTP(expSafeRec, expSafeReq)
	if expSafeRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for read_only PAT on export?include_env=false, got %d %s", expSafeRec.Code, expSafeRec.Body.String())
	}
	if strings.Contains(expSafeRec.Body.String(), "read-only-must-never-see") {
		t.Fatalf("include_env=false leaked .env secret!")
	}
}

func TestHardeningRegistriesListNoSQLiteDeadlock(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)
	orgBID := getOrgIDBySlug(t, h, userBTok, "org-beta")

	for _, pair := range []struct{ oid, name string }{
		{orgAID, "reg-alpha"},
		{orgBID, "reg-beta"},
	} {
		body, _ := json.Marshal(map[string]any{
			"org_id": pair.oid, "name": pair.name, "provider": "ghcr", "url": "https://ghcr.io", "username": "u", "password": "p",
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/registries", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+adminTok)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create registry failed: %d %s", rec.Code, rec.Body.String())
		}
	}

	// Non-superadmin User B calling GET /api/v1/registries (without org_id) must not deadlock on SQLite SetMaxOpenConns(1)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/registries", nil)
	req.Header.Set("Authorization", "Bearer "+userBTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/registries failed: %d %s", rec.Code, rec.Body.String())
	}
	var regs []types.RegistryItem
	_ = json.Unmarshal(rec.Body.Bytes(), &regs)
	if len(regs) != 1 || regs[0].OrgID != orgBID {
		t.Fatalf("expected only Org Beta registry for User B, got %+v", regs)
	}
}

func TestHardeningRemoteCordonedNodeStaysMaintenance(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, _ := setupTwoOrgsForV12(t, h)

	node := &types.Node{ID: "remote-maint-1", OrgID: orgAID, Name: "remote-maint-1", Role: "runtime", Status: "online"}
	if err := srv.Store.UpsertNode(context.Background(), node); err != nil {
		t.Fatalf("UpsertNode: %v", err)
	}
	req := httptest.NewRequest(http.MethodPut, "/api/v1/nodes/remote-maint-1/maintenance", strings.NewReader(`{"maintenance":true}`))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("cordon node failed: %d %s", rec.Code, rec.Body.String())
	}

	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/nodes?org_id="+orgAID, nil)
	listReq.Header.Set("Authorization", "Bearer "+adminTok)
	listRec := httptest.NewRecorder()
	h.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/nodes failed: %d %s", listRec.Code, listRec.Body.String())
	}
	var nodes []types.Node
	_ = json.Unmarshal(listRec.Body.Bytes(), &nodes)
	found := false
	for _, n := range nodes {
		if n.ID == "remote-maint-1" {
			found = true
			if n.Status != "maintenance" {
				t.Fatalf("expected cordoned node status=maintenance, got %q", n.Status)
			}
		}
	}
	if !found {
		t.Fatalf("cordoned node missing from list")
	}
}

func TestHardeningOIDCBlankSecretPreservesExisting(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, _, _ := setupTwoOrgsForV12(t, h)

	initial := auth.OIDCConfig{
		Enabled:      false,
		ProviderName: "Okta",
		IssuerURL:    "https://okta.example.com",
		ClientID:     "cid-1",
		ClientSecret: "initial-oidc-super-secret",
		RedirectURL:  "https://seaport.example.com/api/v1/auth/oidc/callback",
	}
	body1, _ := json.Marshal(initial)
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/settings/oidc", bytes.NewReader(body1))
	req1.Header.Set("Authorization", "Bearer "+adminTok)
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("POST oidc (initial) failed: %d %s", rec1.Code, rec1.Body.String())
	}

	// Update with blank ClientSecret -> previously sealed secret must be preserved in DB
	updated := initial
	updated.ProviderName = "Keycloak"
	updated.ClientSecret = ""
	body2, _ := json.Marshal(updated)
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/settings/oidc", bytes.NewReader(body2))
	req2.Header.Set("Authorization", "Bearer "+adminTok)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("POST oidc (blank secret) failed: %d %s", rec2.Code, rec2.Body.String())
	}

	raw, err := srv.Store.GetSetting(context.Background(), "oidc_config")
	if err != nil {
		t.Fatalf("GetSetting oidc_config: %v", err)
	}
	var saved auth.OIDCConfig
	_ = json.Unmarshal([]byte(raw), &saved)
	if saved.ProviderName != "Keycloak" || saved.ClientSecret == "" {
		t.Fatalf("expected OIDC ClientSecret preserved after blank update, got %+v", saved)
	}
	plain, oerr := srv.Vault.OpenString(saved.ClientSecret)
	if oerr != nil || plain != "initial-oidc-super-secret" {
		t.Fatalf("expected unsealed secret to equal initial secret, got err=%v val=%q", oerr, plain)
	}
}

func TestHardeningCrossOrgImagePullBlocked(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)
	orgBID := getOrgIDBySlug(t, h, userBTok, "org-beta")

	// Create an endpoint in Org B so User B passes authorizeResourceEndpoint
	epBody, _ := json.Marshal(map[string]any{
		"org_id": orgBID, "name": "org-b-ep", "env_type": "docker_standalone", "connect_mode": "seaport_agent",
	})
	epReq := httptest.NewRequest(http.MethodPost, "/api/v1/endpoints", bytes.NewReader(epBody))
	epReq.Header.Set("Authorization", "Bearer "+adminTok)
	epRec := httptest.NewRecorder()
	h.ServeHTTP(epRec, epReq)
	if epRec.Code != http.StatusCreated {
		t.Fatalf("create org B endpoint failed: %d %s", epRec.Code, epRec.Body.String())
	}
	var created struct {
		Endpoint types.Endpoint `json:"endpoint"`
	}
	_ = json.Unmarshal(epRec.Body.Bytes(), &created)

	// User B tries pulling with org_id=Org A to exfiltrate Org A registry creds
	pullBody, _ := json.Marshal(map[string]string{
		"org_id": orgAID,
		"image":  "ghcr.io/org-a/private:latest",
	})
	pullReq := httptest.NewRequest(http.MethodPost, "/api/v1/resources/images/pull?endpoint_id="+created.Endpoint.ID, bytes.NewReader(pullBody))
	pullReq.Header.Set("Authorization", "Bearer "+userBTok)
	pullRec := httptest.NewRecorder()
	h.ServeHTTP(pullRec, pullReq)
	if pullRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 blocking cross-org image pull, got %d %s", pullRec.Code, pullRec.Body.String())
	}
}

func TestHardeningComposeSecurityDenylist(t *testing.T) {
	badManifests := []struct {
		name string
		yaml string
	}{
		{"var_run_mount", "services:\n  a:\n    image: alpine:3.20\n    volumes:\n      - /var/run:/host-run\n"},
		{"env_var_mount", "services:\n  a:\n    image: alpine:3.20\n    volumes:\n      - ${HOST_PATH}:/data\n"},
		{"pid_host", "services:\n  a:\n    image: alpine:3.20\n    pid: host\n"},
		{"ipc_host", "services:\n  a:\n    image: alpine:3.20\n    ipc: host\n"},
		{"devices", "services:\n  a:\n    image: alpine:3.20\n    devices:\n      - /dev/sda:/dev/sda\n"},
		{"sys_admin_cap", "services:\n  a:\n    image: alpine:3.20\n    cap_add:\n      - SYS_ADMIN\n"},
	}
	for _, tc := range badManifests {
		if err := security.ValidateComposeSecurity(tc.yaml, false); err == nil {
			t.Errorf("%s: expected non-superadmin ValidateComposeSecurity to reject risky manifest", tc.name)
		}
		if err := security.ValidateComposeSecurity(tc.yaml, true); err != nil {
			t.Errorf("%s: expected superadmin override to allow manifest, got %v", tc.name, err)
		}
	}
}

func TestHardeningPrometheusMetricsEmitsJobs(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, _ := setupTwoOrgsForV12(t, h)
	projSlug, envID := getDefaultProjectAndEnvForOrg(t, h, adminTok, orgAID)

	// Create a stack + cancelable/queued job in job_queue_leases
	_, err := srv.Queue.Enqueue(context.Background(), queue.EnqueueRequest{
		ServerPartition: "local-node",
		ServiceFIFOKey:  "local-node:test",
		JobType:         "stack_up",
		Payload:         map[string]string{"stack_id": "test"},
	})
	_ = err
	_ = projSlug
	_ = envID

	req := httptest.NewRequest(http.MethodGet, "/api/v1/metrics", nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/metrics failed: %d %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "seaport_nodes_total") || !strings.Contains(body, "# HELP seaport_jobs_total") {
		t.Fatalf("expected prometheus metrics output with seaport_jobs_total, got:\n%s", body)
	}
}

func TestHardeningOrgIDFilterOnLists(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)
	orgBID := getOrgIDBySlug(t, h, userBTok, "org-beta")
	projA, envA := getDefaultProjectAndEnvForOrg(t, h, adminTok, orgAID)
	pBody, _ := json.Marshal(map[string]string{"org_id": orgBID, "name": "Beta Project", "slug": "beta-proj"})
	pReq := httptest.NewRequest(http.MethodPost, "/api/v1/projects", bytes.NewReader(pBody))
	pReq.Header.Set("Authorization", "Bearer "+adminTok)
	pRec := httptest.NewRecorder()
	h.ServeHTTP(pRec, pReq)
	if pRec.Code != http.StatusCreated {
		t.Fatalf("create beta project failed: %d %s", pRec.Code, pRec.Body.String())
	}
	var createdProj types.Project
	_ = json.Unmarshal(pRec.Body.Bytes(), &createdProj)
	eBody, _ := json.Marshal(map[string]string{"project_id": createdProj.ID, "name": "prod", "slug": "prod"})
	eReq := httptest.NewRequest(http.MethodPost, "/api/v1/environments", bytes.NewReader(eBody))
	eReq.Header.Set("Authorization", "Bearer "+adminTok)
	eRec := httptest.NewRecorder()
	h.ServeHTTP(eRec, eReq)
	if eRec.Code != http.StatusCreated {
		t.Fatalf("create beta env failed: %d %s", eRec.Code, eRec.Body.String())
	}
	var createdEnv types.Environment
	_ = json.Unmarshal(eRec.Body.Bytes(), &createdEnv)
	projB, envB := createdProj.Slug, createdEnv.ID

	nodeB := &types.Node{ID: "node-filter-b", OrgID: orgBID, Name: "node-b", Role: "runtime", Status: "online"}
	_ = srv.Store.UpsertNode(context.Background(), nodeB)

	_ = srv.Store.UpsertStack(context.Background(), &types.Stack{
		ID: "stk-alpha-1", EnvID: envA, NodeID: "local-node", Name: "alpha-web", ProjectSlug: projA, DiskPath: "/opt/stacks/a/alpha-web", Status: "saved",
	})
	_ = srv.Store.UpsertStack(context.Background(), &types.Stack{
		ID: "stk-beta-1", EnvID: envB, NodeID: nodeB.ID, Name: "beta-web", ProjectSlug: projB, DiskPath: "/opt/stacks/b/beta-web", Status: "saved",
	})

	// Superadmin filtering stacks by org_id=orgA must receive only Org A stacks
	req := httptest.NewRequest(http.MethodGet, "/api/v1/stacks?org_id="+orgAID, nil)
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/stacks?org_id=orgA failed: %d %s", rec.Code, rec.Body.String())
	}
	var stacks []types.Stack
	_ = json.Unmarshal(rec.Body.Bytes(), &stacks)
	if len(stacks) != 1 || stacks[0].Name != "alpha-web" {
		t.Fatalf("expected only alpha-web for orgA filter, got %+v", stacks)
	}

	// User B requesting orgA lists must be blocked (403)
	for _, ep := range []string{"/api/v1/stacks?org_id=" + orgAID, "/api/v1/jobs?org_id=" + orgAID} {
		fReq := httptest.NewRequest(http.MethodGet, ep, nil)
		fReq.Header.Set("Authorization", "Bearer "+userBTok)
		fRec := httptest.NewRecorder()
		h.ServeHTTP(fRec, fReq)
		if fRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for cross-org %s, got %d %s", ep, fRec.Code, fRec.Body.String())
		}
	}
}

func TestHardeningDeletedUserJWTRejected(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgAID, userBTok := setupTwoOrgsForV12(t, h)
	_ = orgAID

	// Verify userBTok works initially
	okReq := httptest.NewRequest(http.MethodGet, "/api/v1/orgs", nil)
	okReq.Header.Set("Authorization", "Bearer "+userBTok)
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("expected userBTok valid initially, got %d", okRec.Code)
	}

	// Find User B's ID and delete them as superadmin
	uReq := httptest.NewRequest(http.MethodGet, "/api/v1/users", nil)
	uReq.Header.Set("Authorization", "Bearer "+adminTok)
	uRec := httptest.NewRecorder()
	h.ServeHTTP(uRec, uReq)
	var uResp struct {
		Users []struct {
			ID    string `json:"id"`
			Email string `json:"email"`
		} `json:"users"`
	}
	_ = json.Unmarshal(uRec.Body.Bytes(), &uResp)
	var userBID string
	for _, u := range uResp.Users {
		if strings.Contains(u.Email, "beta") {
			userBID = u.ID
		}
	}
	if userBID == "" {
		t.Fatalf("could not locate user B in %+v", uResp.Users)
	}

	dReq := httptest.NewRequest(http.MethodDelete, "/api/v1/users/"+userBID, nil)
	dReq.Header.Set("Authorization", "Bearer "+adminTok)
	dRec := httptest.NewRecorder()
	h.ServeHTTP(dRec, dReq)
	if dRec.Code != http.StatusOK {
		t.Fatalf("delete user B failed: %d %s", dRec.Code, dRec.Body.String())
	}

	// Deleted user's still-unexpired JWT must now return 401
	badReq := httptest.NewRequest(http.MethodGet, "/api/v1/orgs", nil)
	badReq.Header.Set("Authorization", "Bearer "+userBTok)
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for deleted user's JWT, got %d %s", badRec.Code, badRec.Body.String())
	}
}

func TestHardeningUpsertStackReturnsActualID(t *testing.T) {
	srv := newTestServer(t)
	ctx := context.Background()
	h := srv.Handler()
	adminTok, orgAID, _ := setupTwoOrgsForV12(t, h)
	projSlug, envID := getDefaultProjectAndEnvForOrg(t, h, adminTok, orgAID)

	first := &types.Stack{
		ID:          "persisted-stack-id-1",
		EnvID:       envID,
		NodeID:      "local-node",
		Name:        "upsert-check",
		ProjectSlug: projSlug,
		DiskPath:    "/opt/stacks/" + projSlug + "/upsert-check",
		Status:      "saved",
	}
	if err := srv.Store.UpsertStack(ctx, first); err != nil {
		t.Fatalf("first UpsertStack failed: %v", err)
	}

	second := &types.Stack{
		ID:          "ephemeral-unused-id-2",
		EnvID:       envID,
		NodeID:      "local-node",
		Name:        "upsert-check",
		ProjectSlug: projSlug,
		DiskPath:    "/opt/stacks/" + projSlug + "/upsert-check",
		Status:      "running",
	}
	if err := srv.Store.UpsertStack(ctx, second); err != nil {
		t.Fatalf("second UpsertStack failed: %v", err)
	}
	if second.ID != "persisted-stack-id-1" {
		t.Fatalf("expected conflict UpsertStack to populate actual DB ID persisted-stack-id-1, got %q", second.ID)
	}
}
