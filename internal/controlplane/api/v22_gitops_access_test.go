package api_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/queue"
)

func v22Developer(t *testing.T, h http.Handler, adminTok, orgID, role string) string {
	t.Helper()
	email := role + "@alpha.local"
	rec := v22Do(t, h, http.MethodPost, "/api/v1/users", adminTok, map[string]string{
		"email": email, "display_name": role, "password": "AlphaPassword123!", "org_id": orgID, "role": role,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create %s: %d %s", role, rec.Code, rec.Body.String())
	}
	rec = v22Do(t, h, http.MethodPost, "/api/v1/auth/login", "", map[string]string{"email": email, "password": "AlphaPassword123!"})
	var out struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out.Token == "" {
		t.Fatalf("login %s: %s", role, rec.Body.String())
	}
	return out.Token
}

func TestV22AdministratorsAccessModeIsEnforced(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, orgID, _ := setupTwoOrgsForV12(t, h)
	envID := v22FirstEnv(t, h, adminTok)
	devTok := v22Developer(t, h, adminTok, orgID, "developer")
	orgAdminTok := v22Developer(t, h, adminTok, orgID, "org_admin")
	viewerTok := v22Developer(t, h, adminTok, orgID, "viewer")

	body := func(name, mode string) map[string]any {
		return map[string]any{
			"env_id": envID, "project_slug": "core", "name": name, "access_mode": mode,
			"files": map[string]string{"compose_yaml": "services:\n  web:\n    image: topsecret-image\n"},
		}
	}
	ids := map[string]string{}
	for _, mode := range []string{"administrators", "restricted"} {
		rec := v22Do(t, h, http.MethodPost, "/api/v1/stacks", adminTok, body("acl-"+mode, mode))
		var st struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &st)
		if rec.Code != http.StatusCreated {
			t.Fatalf("%s: %d %s", mode, rec.Code, rec.Body.String())
		}
		ids[mode] = st.ID
	}
	for _, tc := range []struct {
		tok, mode string
		want      int
	}{
		{devTok, "administrators", http.StatusForbidden},
		{devTok, "restricted", http.StatusOK},
		{orgAdminTok, "administrators", http.StatusOK},
	} {
		if rec := v22Do(t, h, http.MethodGet, "/api/v1/stacks/"+ids[tc.mode], tc.tok, nil); rec.Code != tc.want {
			t.Fatalf("GET %s: want %d got %d", tc.mode, tc.want, rec.Code)
		}
	}
	if rec := v22Do(t, h, http.MethodGet, "/api/v1/stacks", devTok, nil); strings.Contains(rec.Body.String(), ids["administrators"]) {
		t.Fatal("administrators-only stack listed for developer")
	}
	audit := v22Do(t, h, http.MethodGet, "/api/v1/audit?org_id="+orgID, viewerTok, nil)
	if audit.Code != http.StatusOK || strings.Contains(audit.Body.String(), ids["administrators"]) || !strings.Contains(audit.Body.String(), ids["restricted"]) {
		t.Fatalf("audit visibility wrong: %d %s", audit.Code, audit.Body.String())
	}
	// Re-creating by name must not take the stack over, and developers cannot create administrators-only stacks.
	if rec := v22Do(t, h, http.MethodPost, "/api/v1/stacks", devTok, body("acl-administrators", "restricted")); rec.Code != http.StatusForbidden {
		t.Fatalf("developer overwrote administrators-only stack: %d", rec.Code)
	}
	if rec := v22Do(t, h, http.MethodPost, "/api/v1/stacks", devTok, body("acl-dev", "administrators")); rec.Code != http.StatusForbidden {
		t.Fatalf("developer created administrators-only stack: %d", rec.Code)
	}
	dup := body("acl-restricted", "restricted")
	dup["create_only"] = true
	if rec := v22Do(t, h, http.MethodPost, "/api/v1/stacks", adminTok, dup); rec.Code != http.StatusConflict {
		t.Fatalf("create_only duplicate: want 409 got %d", rec.Code)
	}
	clone := v22Do(t, h, http.MethodPost, "/api/v1/stacks/"+ids["administrators"]+"/clone", adminTok, map[string]any{"new_name": "acl-clone"})
	var cloned struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(clone.Body.Bytes(), &cloned)
	if rec := v22Do(t, h, http.MethodGet, "/api/v1/stacks/"+cloned.ID, devTok, nil); clone.Code != http.StatusCreated || rec.Code != http.StatusForbidden {
		t.Fatalf("clone lost access mode: clone=%d get=%d", clone.Code, rec.Code)
	}
}

func TestV22GitOpsWebhookAndSync(t *testing.T) {
	repoURL, _ := newV22GitHTTPServer(t, map[string]string{
		"docker-compose.yml": "services:\n  web:\n    image: nginx:1\n",
		".env":               "REPO=1\nSHARED=repo\n",
	})
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, _, _ := setupTwoOrgsForV12(t, h)
	envID := v22FirstEnv(t, h, adminTok)

	create := func(name string, gitops bool) string {
		rec := v22Do(t, h, http.MethodPost, "/api/v1/stacks", adminTok, map[string]any{
			"env_id": envID, "project_slug": "core", "name": name, "build_method": "git_repository",
			"files": map[string]string{"dot_env": "SHARED=ui\n"},
			"git":   map[string]any{"repo_url": repoURL, "gitops_updates": gitops, "webhook_secret": "whsec_v22"},
		})
		var st struct {
			ID string `json:"id"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &st)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create %s: %d %s", name, rec.Code, rec.Body.String())
		}
		return st.ID
	}
	onID, offID := create("hook-on", true), create("hook-off", false)

	var stored string
	_ = srv.Store.QueryRow(t.Context(), `SELECT webhook_secret_enc FROM git_sources WHERE stack_id = ?`, onID).Scan(&stored)
	if !strings.HasPrefix(stored, "gcm:") {
		t.Fatalf("webhook secret not sealed: %q", stored)
	}
	push := func(id string) *httptest.ResponseRecorder {
		body := `{"ref":"refs/heads/main","after":"abc","commits":[{"modified":["docker-compose.yml"]}]}`
		mac := hmac.New(sha256.New, []byte("whsec_v22"))
		mac.Write([]byte(body))
		req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/git/"+id, strings.NewReader(body))
		req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	if rec := push(onID); rec.Code != http.StatusAccepted {
		t.Fatalf("webhook: want 202 got %d %s", rec.Code, rec.Body.String())
	}
	if rec := push(offID); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "skipped") {
		t.Fatalf("webhook with updates disabled: %d %s", rec.Code, rec.Body.String())
	}

	// Push a new commit to the published repository, then run the queued job type directly.
	root := t.TempDir()
	v22Git(t, root, "clone", repoURL, "w")
	work := filepath.Join(root, "w")
	_ = os.WriteFile(filepath.Join(work, "docker-compose.yml"), []byte("services:\n  web:\n    image: nginx:2\n"), 0o644)
	_ = os.WriteFile(filepath.Join(work, ".env"), []byte("REPO=2\nSHARED=repo2\n"), 0o644)
	v22Git(t, work, "commit", "-am", "update")
	v22Git(t, work, "push", v22BarePath(t, repoURL), "main")

	payload, _ := json.Marshal(map[string]string{"stack_id": onID})
	// No compose runner exists in tests, so the final "up" fails; the file sync before it must have succeeded.
	_ = srv.ExecuteJob(t.Context(), &queue.Job{ID: "j1", JobType: "gitops_deploy", Payload: payload})
	get := v22Do(t, h, http.MethodGet, "/api/v1/stacks/"+onID, adminTok, nil)
	var detail struct {
		Files struct {
			ComposeYAML string `json:"compose_yaml"`
			DotEnv      string `json:"dot_env"`
		} `json:"files"`
	}
	_ = json.Unmarshal(get.Body.Bytes(), &detail)
	if !strings.Contains(detail.Files.ComposeYAML, "nginx:2") || detail.Files.DotEnv != "REPO=2\nSHARED=ui\n" {
		t.Fatalf("sync result wrong: %s", get.Body.String())
	}
}
