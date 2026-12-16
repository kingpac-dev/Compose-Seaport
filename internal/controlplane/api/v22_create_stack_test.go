package api_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/kingpac-dev/compose-seaport/internal/controlplane/api"
)

func v22Git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-c", "user.name=seaport-test", "-c", "user.email=test@seaport.local", "-c", "init.defaultBranch=main", "-c", "core.autocrlf=false"}, args...)
	cmd := exec.Command("git", full...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

var v22BareRepos sync.Map

func v22BarePath(t *testing.T, repoURL string) string {
	t.Helper()
	p, ok := v22BareRepos.Load(repoURL)
	if !ok {
		t.Fatalf("unknown test repository %s", repoURL)
	}
	return p.(string)
}

// newV22GitHTTPServer publishes a bare repo over Git Smart HTTP (git http-backend via net/http/cgi)
// and records the Authorization headers it receives.
func newV22GitHTTPServer(t *testing.T, files map[string]string) (repoURL string, authHeaders func() []string) {
	t.Helper()
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git CLI not available")
	}
	root := t.TempDir()
	work := filepath.Join(root, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	v22Git(t, work, "init", "-b", "main")
	for name, content := range files {
		p := filepath.Join(work, filepath.FromSlash(name))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	v22Git(t, work, "add", "-A")
	v22Git(t, work, "commit", "-m", "initial")
	projectRoot := filepath.Join(root, "srv")
	_ = os.MkdirAll(projectRoot, 0o755)
	v22Git(t, root, "clone", "--bare", work, filepath.Join(projectRoot, "app.git"))

	var mu sync.Mutex
	var seen []string
	backend := &cgi.Handler{
		Path: gitBin,
		Args: []string{"http-backend"},
		Env: []string{
			"GIT_PROJECT_ROOT=" + projectRoot,
			"GIT_HTTP_EXPORT_ALL=1",
		},
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Get("Authorization"))
		mu.Unlock()
		backend.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	v22BareRepos.Store(ts.URL+"/app.git", filepath.Join(projectRoot, "app.git"))
	return ts.URL + "/app.git", func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string{}, seen...)
	}
}

func v22Do(t *testing.T, h http.Handler, method, path, tok string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		buf = bytes.NewReader(raw)
	} else {
		buf = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, buf)
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func v22FirstEnv(t *testing.T, h http.Handler, tok string) string {
	t.Helper()
	rec := v22Do(t, h, http.MethodGet, "/api/v1/environments", tok, nil)
	var envs []struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &envs)
	if len(envs) == 0 {
		t.Fatalf("no environments: %s", rec.Body.String())
	}
	return envs[0].ID
}

func TestV22CreateStackWebEditorAndUpload(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, _, _ := setupTwoOrgsForV12(t, h)
	envID := v22FirstEnv(t, h, adminTok)

	for _, method := range []string{"web_editor", "upload"} {
		name := "v22-" + strings.ReplaceAll(method, "_", "-")
		rec := v22Do(t, h, http.MethodPost, "/api/v1/stacks", adminTok, map[string]any{
			"env_id": envID, "node_id": "local-node", "project_slug": "core", "name": name,
			"build_method": method, "access_mode": "administrators",
			"files": map[string]string{
				"compose_filename": "compose.yaml",
				"compose_yaml":     "services:\n  web:\n    image: nginx:${TAG:-alpine}\n",
				"dot_env":          "TAG=1.27-alpine\n",
			},
		})
		if rec.Code != http.StatusCreated {
			t.Fatalf("%s: expected 201, got %d %s", method, rec.Code, rec.Body.String())
		}
		var created struct {
			ID          string `json:"id"`
			BuildMethod string `json:"build_method"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &created)
		if created.ID == "" || created.BuildMethod != method {
			t.Fatalf("%s: unexpected create response %s", method, rec.Body.String())
		}
		get := v22Do(t, h, http.MethodGet, "/api/v1/stacks/"+created.ID, adminTok, nil)
		var detail struct {
			BuildConfig struct {
				BuildMethod string `json:"build_method"`
				AccessMode  string `json:"access_mode"`
			} `json:"build_config"`
			Files struct {
				DotEnv string `json:"dot_env"`
			} `json:"files"`
		}
		_ = json.Unmarshal(get.Body.Bytes(), &detail)
		if detail.BuildConfig.BuildMethod != method || detail.BuildConfig.AccessMode != "administrators" {
			t.Fatalf("%s: expected build_config persisted, got %s", method, get.Body.String())
		}
		if !strings.Contains(detail.Files.DotEnv, "TAG=1.27-alpine") {
			t.Fatalf("%s: expected .env written to disk, got %s", method, get.Body.String())
		}
	}

	bad := v22Do(t, h, http.MethodPost, "/api/v1/stacks", adminTok, map[string]any{
		"env_id": envID, "project_slug": "core", "name": "v22-bad", "build_method": "ftp",
		"files": map[string]string{"compose_yaml": "services: {}\n"},
	})
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unsupported build_method, got %d", bad.Code)
	}
}

func TestV22CreateStackFromGitRepositoryWithVaultAuth(t *testing.T) {
	repoURL, authHeaders := newV22GitHTTPServer(t, map[string]string{
		"deploy/docker-compose.yml": "services:\n  api:\n    image: nginx:1.27-alpine\n    environment:\n      MODE: base\n",
		"deploy/prod.yml":           "services:\n  api:\n    environment:\n      MODE: prod\n",
		"deploy/stack.env":          "REPO_KEY=from-repo\nSHARED=repo\n",
	})
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, _, _ := setupTwoOrgsForV12(t, h)
	envID := v22FirstEnv(t, h, adminTok)

	const pat = "glpat-V22SuperSecretToken"
	rec := v22Do(t, h, http.MethodPost, "/api/v1/stacks", adminTok, map[string]any{
		"env_id": envID, "node_id": "local-node", "project_slug": "core", "name": "v22-git",
		"build_method": "git_repository",
		"files":        map[string]string{"dot_env": "SHARED=ui\nUI_KEY=1\n"},
		"git": map[string]any{
			"repo_url":         repoURL,
			"reference":        "refs/heads/main",
			"compose_path":     "deploy/docker-compose.yml",
			"additional_paths": []string{"deploy/prod.yml"},
			"auth_enabled":     true,
			"auth_username":    "deployer",
			"auth_password":    pat,
			"gitops_updates":   true,
			"webhook_secret":   "whsec_v22",
		},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating git stack, got %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), pat) {
		t.Fatalf("PAT leaked in create response")
	}
	var created struct {
		ID        string `json:"id"`
		CommitSHA string `json:"commit_sha"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if created.CommitSHA == "" {
		t.Fatalf("expected commit_sha in response: %s", rec.Body.String())
	}

	sawBasic := false
	for _, hdr := range authHeaders() {
		if strings.HasPrefix(hdr, "Basic ") {
			sawBasic = true
		}
	}
	if !sawBasic {
		t.Fatalf("expected git client to send Authorization: Basic header via GIT_CONFIG env")
	}

	var encPass string
	if err := srv.Store.QueryRow(t.Context(), `SELECT auth_password_enc FROM git_stack_configs WHERE stack_id = ?`, created.ID).Scan(&encPass); err != nil {
		t.Fatal(err)
	}
	if encPass == "" || strings.Contains(encPass, pat) || !strings.HasPrefix(encPass, "gcm:") {
		t.Fatalf("expected Vault-sealed password, got %q", encPass)
	}
	var gsCount int
	_ = srv.Store.QueryRow(t.Context(), `SELECT COUNT(*) FROM git_sources WHERE stack_id = ?`, created.ID).Scan(&gsCount)
	if gsCount != 1 {
		t.Fatalf("expected git_sources row auto-created, got %d", gsCount)
	}

	get := v22Do(t, h, http.MethodGet, "/api/v1/stacks/"+created.ID, adminTok, nil)
	body := get.Body.String()
	if strings.Contains(body, pat) || strings.Contains(body, "gcm:") {
		t.Fatalf("secret material leaked in stack detail: %s", body)
	}
	var detail struct {
		BuildConfig struct {
			BuildMethod     string   `json:"build_method"`
			HasAuthPassword bool     `json:"has_auth_password"`
			ComposePath     string   `json:"compose_path"`
			AdditionalPaths []string `json:"additional_paths"`
		} `json:"build_config"`
		Files struct {
			ComposeFilename string `json:"compose_filename"`
			ComposeYAML     string `json:"compose_yaml"`
			DotEnv          string `json:"dot_env"`
		} `json:"files"`
	}
	_ = json.Unmarshal(get.Body.Bytes(), &detail)
	if detail.BuildConfig.BuildMethod != "git_repository" || !detail.BuildConfig.HasAuthPassword || detail.BuildConfig.ComposePath != "deploy/docker-compose.yml" || len(detail.BuildConfig.AdditionalPaths) != 1 {
		t.Fatalf("unexpected build_config: %s", body)
	}
	if detail.Files.ComposeFilename != "docker-compose.yml" || !strings.Contains(detail.Files.ComposeYAML, "MODE: prod") {
		t.Fatalf("expected merged compose written File-First, got %s", body)
	}
	if !strings.Contains(detail.Files.DotEnv, "REPO_KEY=from-repo") || !strings.Contains(detail.Files.DotEnv, "SHARED=ui") || !strings.Contains(detail.Files.DotEnv, "UI_KEY=1") {
		t.Fatalf("expected merged .env (UI overrides repo), got %q", detail.Files.DotEnv)
	}
}

func TestV22CreateStackGitSSRFAndComposePolicy(t *testing.T) {
	repoURL, _ := newV22GitHTTPServer(t, map[string]string{
		"docker-compose.yml": "services:\n  pwn:\n    image: alpine\n    privileged: true\n",
	})

	// SSRF guard: private URLs blocked when AllowPrivateURLs=false.
	srv := newTestServer(t)
	srv.Cfg.AllowPrivateURLs = false
	h := srv.Handler()
	adminTok, _, userBTok := setupTwoOrgsForV12(t, h)
	envID := v22FirstEnv(t, h, adminTok)
	rec := v22Do(t, h, http.MethodPost, "/api/v1/stacks", adminTok, map[string]any{
		"env_id": envID, "project_slug": "core", "name": "v22-ssrf", "build_method": "git_repository",
		"git": map[string]any{"repo_url": repoURL},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 SSRF block for private repo url, got %d %s", rec.Code, rec.Body.String())
	}
	missing := v22Do(t, h, http.MethodPost, "/api/v1/stacks", adminTok, map[string]any{
		"env_id": envID, "project_slug": "core", "name": "v22-nourl", "build_method": "git_repository",
	})
	if missing.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when git.repo_url missing, got %d", missing.Code)
	}

	// Compose security policy still applies to Git-fetched YAML for non-superadmins.
	srv.Cfg.AllowPrivateURLs = true
	orgBID := getOrgIDBySlug(t, h, userBTok, "org-beta")
	pRec := v22Do(t, h, http.MethodPost, "/api/v1/projects", adminTok, map[string]string{"org_id": orgBID, "name": "Beta", "slug": "beta-proj"})
	var proj struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(pRec.Body.Bytes(), &proj)
	eRec := v22Do(t, h, http.MethodPost, "/api/v1/environments", adminTok, map[string]string{"project_id": proj.ID, "name": "prod", "slug": "prod"})
	var envObj struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(eRec.Body.Bytes(), &envObj)
	envB := envObj.ID
	if envB == "" {
		t.Fatalf("create beta env failed: %d %s", eRec.Code, eRec.Body.String())
	}
	blocked := v22Do(t, h, http.MethodPost, "/api/v1/stacks", userBTok, map[string]any{
		"env_id": envB, "project_slug": "core", "name": "v22-priv", "build_method": "git_repository",
		"git": map[string]any{"repo_url": repoURL},
	})
	if blocked.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for privileged compose fetched from git, got %d %s", blocked.Code, blocked.Body.String())
	}
}

func TestV22CustomTemplateDotEnvOverride(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	adminTok, _, _ := setupTwoOrgsForV12(t, h)
	envID := v22FirstEnv(t, h, adminTok)
	rec := v22Do(t, h, http.MethodPost, "/api/v1/templates/deploy", adminTok, map[string]any{
		"env_id": envID, "node_id": "local-node", "project_slug": "core", "stack_name": "v22-tpl",
		"template": map[string]any{
			"id": "inline-v22", "name": "Inline", "compose_yaml": "services:\n  web:\n    image: nginx:${TAG}\n",
			"variables": []map[string]any{{"name": "TAG", "default": "1.27"}},
		},
		"values":           map[string]string{"TAG": "1.27-alpine"},
		"dot_env_override": "EXTRA=yes\n",
		"access_mode":      "administrators",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 deploying template, got %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		ID          string `json:"id"`
		BuildMethod string `json:"build_method"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if created.BuildMethod != "custom_template" {
		t.Fatalf("expected build_method custom_template, got %s", rec.Body.String())
	}
	get := v22Do(t, h, http.MethodGet, "/api/v1/stacks/"+created.ID, adminTok, nil)
	if !strings.Contains(get.Body.String(), `"build_method":"custom_template"`) || !strings.Contains(get.Body.String(), "EXTRA=yes") {
		t.Fatalf("expected custom_template build_config + merged env, got %s", get.Body.String())
	}
}

var _ = api.NewServer
