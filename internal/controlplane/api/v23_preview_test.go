package api_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kingpac-dev/compose-seaport/internal/agent/composeclient"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/api"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/queue"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

// v23Compose records every Compose action instead of running Docker.
type v23Compose struct {
	calls []v23ComposeCall
}

type v23ComposeCall struct {
	Action        string
	Opts          composeclient.DeployOptions
	RemoveVolumes bool
}

func (c *v23Compose) record(action string, o composeclient.DeployOptions, removeVolumes bool) error {
	c.calls = append(c.calls, v23ComposeCall{Action: action, Opts: o, RemoveVolumes: removeVolumes})
	return nil
}

func (c *v23Compose) summary() string {
	parts := make([]string, 0, len(c.calls))
	for _, call := range c.calls {
		parts = append(parts, call.Action+" "+call.Opts.ProjectName)
	}
	return strings.Join(parts, ", ")
}

func (c *v23Compose) ConfigResolved(context.Context, composeclient.DeployOptions) (*types.ResolvedComposeResult, error) {
	return &types.ResolvedComposeResult{}, nil
}
func (c *v23Compose) Up(_ context.Context, o composeclient.DeployOptions, _ func(string)) error {
	return c.record("up", o, false)
}
func (c *v23Compose) Down(_ context.Context, o composeclient.DeployOptions, removeVolumes bool) error {
	return c.record("down", o, removeVolumes)
}
func (c *v23Compose) Ps(context.Context, composeclient.DeployOptions) ([]types.ServiceStatus, error) {
	return nil, nil
}
func (c *v23Compose) Pull(_ context.Context, o composeclient.DeployOptions, _ func(string)) error {
	return c.record("pull", o, false)
}
func (c *v23Compose) Restart(_ context.Context, o composeclient.DeployOptions, _ func(string)) error {
	return c.record("restart", o, false)
}

type v23Env struct {
	t        *testing.T
	srv      *api.Server
	h        http.Handler
	compose  *v23Compose
	tok      string
	otherTok string // a user of another organization
	orgID    string
	envID    string
	repoURL  string
	stackID  string
	secret   string
	repoName string
}

const v23MainCompose = "services:\n  web:\n    image: nginx:main\n    container_name: prod-web\n    ports: [\"8080:80\"]\n    volumes: [\"data:/data\"]\nvolumes:\n  data:\n    name: prod_data\n"

// newV23Env creates stack "prod-web" from a Git repository, with a Vault secret and a value edited in its .env.
func newV23Env(t *testing.T, previews bool) *v23Env {
	t.Helper()
	repoURL, _ := newV22GitHTTPServer(t, map[string]string{"docker-compose.yml": v23MainCompose, ".env": "TAG=main\n"})
	srv := newTestServer(t)
	e := &v23Env{t: t, srv: srv, h: srv.Handler(), compose: &v23Compose{}, repoURL: repoURL, secret: "whsec_v23", repoName: "org/app"}
	srv.LocalAgent.Compose = e.compose
	e.tok, e.orgID, e.otherTok = setupTwoOrgsForV12(t, e.h)
	e.envID = v22FirstEnv(t, e.h, e.tok)
	rec := v22Do(t, e.h, http.MethodPost, "/api/v1/stacks", e.tok, map[string]any{
		"env_id": e.envID, "project_slug": "core", "name": "prod-web", "build_method": "git_repository",
		"files": map[string]string{"dot_env": "PROD_ONLY=edited-in-ui\n"},
		"git":   map[string]any{"repo_url": repoURL, "gitops_updates": true, "webhook_secret": e.secret},
	})
	var st struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &st)
	if rec.Code != http.StatusCreated || st.ID == "" {
		t.Fatalf("create stack: %d %s", rec.Code, rec.Body.String())
	}
	e.stackID = st.ID
	if rec := v22Do(t, e.h, http.MethodPost, "/api/v1/secrets", e.tok, map[string]string{
		"org_id": e.orgID, "scope_type": "env", "scope_id": e.envID, "key_name": "PROD_DB_PASSWORD", "value": "vault-prod-secret",
	}); rec.Code != http.StatusCreated {
		t.Fatalf("set secret: %d %s", rec.Code, rec.Body.String())
	}
	if previews {
		e.saveSource(map[string]any{"pr_preview_enabled": true, "preview_env": "PREVIEW_DB=sandbox\n"})
	}
	return e
}

func (e *v23Env) saveSource(extra map[string]any) *httptest.ResponseRecorder {
	e.t.Helper()
	body := map[string]any{"stack_id": e.stackID, "provider": "github", "repo_url": e.repoURL, "branch": "main", "watch_paths": []string{}}
	for k, v := range extra {
		body[k] = v
	}
	rec := v22Do(e.t, e.h, http.MethodPost, "/api/v1/gitops/sources", e.tok, body)
	if rec.Code != http.StatusCreated {
		e.t.Fatalf("save git source: %d %s", rec.Code, rec.Body.String())
	}
	return rec
}

// pushBranch publishes a branch with the given files to the test repository.
func (e *v23Env) pushBranch(branch string, files map[string]string) {
	e.t.Helper()
	root := e.t.TempDir()
	v22Git(e.t, root, "clone", e.repoURL, "w")
	work := filepath.Join(root, "w")
	if v22Git(e.t, work, "ls-remote", "--heads", "origin", branch) != "" {
		v22Git(e.t, work, "checkout", branch)
	} else {
		v22Git(e.t, work, "checkout", "-b", branch)
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(work, name), []byte(content), 0o644); err != nil {
			e.t.Fatal(err)
		}
	}
	v22Git(e.t, work, "add", "-A")
	v22Git(e.t, work, "commit", "-m", "change on "+branch)
	v22Git(e.t, work, "push", v22BarePath(e.t, e.repoURL), branch)
}

// pullRequest delivers a signed GitHub pull_request webhook and returns the response.
func (e *v23Env) pullRequest(action string, number int, branch, headRepo string) *httptest.ResponseRecorder {
	e.t.Helper()
	body := fmt.Sprintf(`{"action":%q,"number":%d,"pull_request":{"head":{"ref":%q,"sha":"abc1234","repo":{"id":0,"full_name":%q}},"base":{"ref":"main","repo":{"id":0,"full_name":%q}}}}`,
		action, number, branch, headRepo, e.repoName)
	mac := hmac.New(sha256.New, []byte(e.secret))
	mac.Write([]byte(body))
	req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/git/"+e.stackID, strings.NewReader(body))
	req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	req.Header.Set("X-GitHub-Event", "pull_request")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

// runQueued executes the job a webhook response announced, exactly as a queue worker would.
func (e *v23Env) runQueued(rec *httptest.ResponseRecorder) (*queue.Job, error) {
	e.t.Helper()
	var job queue.Job
	if rec.Code != http.StatusAccepted || json.Unmarshal(rec.Body.Bytes(), &job) != nil || job.ID == "" {
		e.t.Fatalf("expected a queued job, got %d %s", rec.Code, rec.Body.String())
	}
	e.compose.calls = nil
	return &job, e.srv.ExecuteJob(e.t.Context(), &job)
}

func (e *v23Env) stacks() map[string]types.Stack {
	e.t.Helper()
	rec := v22Do(e.t, e.h, http.MethodGet, "/api/v1/stacks", e.tok, nil)
	var list []types.Stack
	_ = json.Unmarshal(rec.Body.Bytes(), &list)
	out := map[string]types.Stack{}
	for _, st := range list {
		out[st.Name] = st
	}
	return out
}

func (e *v23Env) files(stackID string) types.StackFiles {
	e.t.Helper()
	rec := v22Do(e.t, e.h, http.MethodGet, "/api/v1/stacks/"+stackID, e.tok, nil)
	var detail struct {
		Files types.StackFiles `json:"files"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &detail)
	return detail.Files
}

func (e *v23Env) lastDeployment(stackID string) (status, logs string) {
	_ = e.srv.Store.QueryRow(e.t.Context(), `SELECT status, logs_text FROM deployments WHERE stack_id = ? ORDER BY finished_at DESC LIMIT 1`, stackID).Scan(&status, &logs)
	return status, logs
}

func TestV23PullRequestPreviewNeverTouchesTheStack(t *testing.T) {
	e := newV23Env(t, true)
	mainBefore := e.files(e.stackID)
	e.pushBranch("feature-x", map[string]string{
		"docker-compose.yml": strings.ReplaceAll(v23MainCompose, "nginx:main", "nginx:feature"),
		".env":               "TAG=feature\n",
	})

	// Opening the pull request deploys a separate stack and Compose project.
	job, err := e.runQueued(e.pullRequest("opened", 7, "feature-x", e.repoName))
	if err != nil {
		t.Fatalf("preview deploy failed: %v", err)
	}
	if job.JobType != "gitops_deploy_preview" || !strings.HasSuffix(job.ServiceFIFOKey, ":"+e.stackID+":pr-7") || job.MaxAttempts != 1 {
		t.Fatalf("unexpected preview job: %+v", job)
	}
	if got := e.compose.summary(); got != "up prod-web-pr-7" {
		t.Fatalf("compose must only start the preview project, got %q", got)
	}
	up := e.compose.calls[0].Opts
	if !up.IsolateEnv || !up.RemoveOrphans || len(up.ExtraEnv) != 0 || !strings.HasSuffix(filepath.ToSlash(up.StackDir), "/core/prod-web-pr-7") {
		t.Fatalf("preview must run isolated, without vault secrets, in its own folder: %+v", up)
	}
	all := e.stacks()
	preview, ok := all["prod-web-pr-7"]
	if !ok || preview.PreviewOf != e.stackID || preview.PreviewPR != 7 || preview.Status != "running" {
		t.Fatalf("preview stack missing or not linked: %+v", all)
	}
	if main := all["prod-web"]; main.Status != "saved" || main.PreviewOf != "" {
		t.Fatalf("the stack itself must be untouched: %+v", main)
	}
	if after := e.files(e.stackID); after != mainBefore {
		t.Fatalf("the stack's files changed:\n%+v\n%+v", mainBefore, after)
	}
	pf := e.files(preview.ID)
	for _, forbidden := range []string{"container_name", "8080", "prod_data"} {
		if strings.Contains(pf.ComposeYAML, forbidden) {
			t.Fatalf("preview compose still contains %q:\n%s", forbidden, pf.ComposeYAML)
		}
	}
	if !strings.Contains(pf.ComposeYAML, "nginx:feature") {
		t.Fatalf("preview must run the pull request branch:\n%s", pf.ComposeYAML)
	}
	if !strings.Contains(pf.DotEnv, "TAG=feature") || !strings.Contains(pf.DotEnv, "PREVIEW_DB=sandbox") || strings.Contains(pf.DotEnv, "PROD_ONLY") {
		t.Fatalf("preview .env must be branch + preview variables only, got %q", pf.DotEnv)
	}
	if status, logs := e.lastDeployment(preview.ID); status != "completed" || !strings.Contains(logs, "[preview] service web: removed container_name") {
		t.Fatalf("deployment must be recorded on the preview with its adaptations: %s %q", status, logs)
	}

	// The same action gives the stack its vault secrets and the preview none.
	for _, tc := range []struct {
		id         string
		wantSecret bool
	}{{e.stackID, true}, {preview.ID, false}} {
		e.compose.calls = nil
		payload, _ := json.Marshal(map[string]string{"stack_id": tc.id, "action": "up"})
		if err := e.srv.ExecuteJob(t.Context(), &queue.Job{ID: "manual-" + tc.id, JobType: "stack_up", Payload: payload}); err != nil {
			t.Fatal(err)
		}
		got := e.compose.calls[0].Opts
		if _, has := got.ExtraEnv["PROD_DB_PASSWORD"]; has != tc.wantSecret || got.IsolateEnv == tc.wantSecret {
			t.Fatalf("vault secret / isolation wrong for %s: %+v", got.ProjectName, got)
		}
	}

	// A value edited on the preview survives the next push; values from the branch follow the branch.
	if rec := v22Do(t, e.h, http.MethodPut, "/api/v1/stacks/"+preview.ID, e.tok, map[string]any{
		"files": types.StackFiles{ComposeFilename: pf.ComposeFilename, ComposeYAML: pf.ComposeYAML, DotEnv: pf.DotEnv + "LOCAL_EDIT=1\n"},
	}); rec.Code != http.StatusOK {
		t.Fatalf("edit preview: %d %s", rec.Code, rec.Body.String())
	}
	e.pushBranch("feature-x", map[string]string{".env": "TAG=feature2\n"})
	if _, err := e.runQueued(e.pullRequest("synchronize", 7, "feature-x", e.repoName)); err != nil {
		t.Fatalf("preview update failed: %v", err)
	}
	if env := e.files(preview.ID).DotEnv; !strings.Contains(env, "TAG=feature2") || !strings.Contains(env, "LOCAL_EDIT=1") || len(e.stacks()) != 2 {
		t.Fatalf("update must reuse the preview and rebase its .env, got %q", env)
	}

	// Closing the pull request removes the preview and nothing else, even with previews switched off meanwhile.
	e.saveSource(map[string]any{"pr_preview_enabled": false})
	if _, err := e.runQueued(e.pullRequest("closed", 7, "feature-x", e.repoName)); err != nil {
		t.Fatalf("cleanup failed: %v", err)
	}
	if len(e.compose.calls) != 1 {
		t.Fatalf("cleanup must run exactly one compose action, got %q", e.compose.summary())
	}
	down := e.compose.calls[0]
	if down.Action != "down" || down.Opts.ProjectName != "prod-web-pr-7" || !down.Opts.ProjectOnly || !down.RemoveVolumes {
		t.Fatalf("cleanup must remove the preview project by name with its volumes: %+v", down)
	}
	all = e.stacks()
	// The stack was started by hand above; closing a pull request used to stop it.
	if _, still := all["prod-web-pr-7"]; still || all["prod-web"].Status != "running" {
		t.Fatalf("after cleanup only the stack itself may remain, still running: %+v", all)
	}
	if _, err := os.Stat(filepath.Join(preview.DiskPath, pf.ComposeFilename)); !os.IsNotExist(err) {
		t.Fatalf("preview files must be deleted: %v", err)
	}
	if after := e.files(e.stackID); after != mainBefore {
		t.Fatalf("the stack's files changed during cleanup")
	}
	if status, logs := e.lastDeployment(e.stackID); status != "completed" || !strings.Contains(logs, "PR #7 preview prod-web-pr-7 removed") {
		t.Fatalf("cleanup must be recorded on the stack: %s %q", status, logs)
	}
	// With previews off and no preview left, another close event starts nothing.
	if rec := e.pullRequest("closed", 7, "feature-x", e.repoName); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "skipped") {
		t.Fatalf("closed without preview: %d %s", rec.Code, rec.Body.String())
	}
}

func TestV23PullRequestPreviewGuards(t *testing.T) {
	e := newV23Env(t, false)
	e.pushBranch("feature-x", map[string]string{".env": "TAG=feature\n"})

	// Previews are off unless somebody switches them on.
	if rec := e.pullRequest("opened", 1, "feature-x", e.repoName); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "disabled") {
		t.Fatalf("previews must be opt-in: %d %s", rec.Code, rec.Body.String())
	}
	saved := e.saveSource(map[string]any{"pr_preview_enabled": true, "preview_env": "PREVIEW_TOKEN=tok-123\n"})
	if strings.Contains(saved.Body.String(), "tok-123") || !strings.Contains(saved.Body.String(), `"has_preview_env":true`) {
		t.Fatalf("preview variables are write-only: %s", saved.Body.String())
	}
	if list := v22Do(t, e.h, http.MethodGet, "/api/v1/gitops/sources", e.tok, nil); strings.Contains(list.Body.String(), "tok-123") || !strings.Contains(list.Body.String(), `"has_preview_env":true`) {
		t.Fatalf("source list leaks or hides preview variables: %s", list.Body.String())
	}
	var stored string
	_ = e.srv.Store.QueryRow(t.Context(), `SELECT env_enc FROM git_preview_envs WHERE stack_id = ?`, e.stackID).Scan(&stored)
	if !strings.HasPrefix(stored, "gcm:") {
		t.Fatalf("preview variables must be sealed, got %q", stored)
	}

	// A fork can push anything to its own branch, so it never gets a preview.
	if rec := e.pullRequest("opened", 2, "feature-x", "attacker/app"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "fork") {
		t.Fatalf("fork must be skipped: %d %s", rec.Code, rec.Body.String())
	}

	// An existing stack with the preview's name is never taken over.
	clash := v22Do(t, e.h, http.MethodPost, "/api/v1/stacks", e.tok, map[string]any{
		"env_id": e.envID, "project_slug": "core", "name": "prod-web-pr-3",
		"files": map[string]string{"compose_yaml": "services:\n  keep:\n    image: redis:7\n"},
	})
	var clashStack struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(clash.Body.Bytes(), &clashStack)
	if _, err := e.runQueued(e.pullRequest("opened", 3, "feature-x", e.repoName)); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("name clash must fail the preview, got %v", err)
	}
	if got := e.files(clashStack.ID).ComposeYAML; !strings.Contains(got, "redis:7") || len(e.compose.calls) != 0 {
		t.Fatalf("existing stack was changed or started: %q / %q", got, e.compose.summary())
	}
	if status, logs := e.lastDeployment(e.stackID); status != "failed" || !strings.Contains(logs, "already exists") {
		t.Fatalf("the failure must be visible on the stack: %s %q", status, logs)
	}

	// A branch that asks for more than a preview may have is rejected before anything is written.
	e.pushBranch("evil", map[string]string{"docker-compose.yml": "services:\n  web:\n    image: nginx:1\n    privileged: \"true\"\n    volumes: [\"/:/host\"]\n"})
	if _, err := e.runQueued(e.pullRequest("opened", 4, "evil", e.repoName)); err == nil || !strings.Contains(err.Error(), "preview policy") {
		t.Fatalf("policy violation must fail the preview, got %v", err)
	}
	if _, exists := e.stacks()["prod-web-pr-4"]; exists || len(e.compose.calls) != 0 {
		t.Fatalf("rejected preview must leave nothing behind")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(e.stacks()["prod-web"].DiskPath), "prod-web-pr-4")); !os.IsNotExist(err) {
		t.Fatalf("rejected preview left a folder: %v", err)
	}

	// Deleting the stack removes its previews first; deleting a preview by hand works the same way.
	for _, pr := range []int{5, 6} {
		if _, err := e.runQueued(e.pullRequest("opened", pr, "feature-x", e.repoName)); err != nil {
			t.Fatalf("preview %d: %v", pr, err)
		}
	}
	e.compose.calls = nil
	if rec := v22Do(t, e.h, http.MethodDelete, "/api/v1/stacks/"+e.stacks()["prod-web-pr-5"].ID, e.tok, nil); rec.Code != http.StatusOK {
		t.Fatalf("delete preview: %d %s", rec.Code, rec.Body.String())
	}
	if got := e.compose.summary(); got != "down prod-web-pr-5" || !e.compose.calls[0].Opts.ProjectOnly {
		t.Fatalf("deleting a preview must remove its project by name, got %q", got)
	}
	e.compose.calls = nil
	if rec := v22Do(t, e.h, http.MethodDelete, "/api/v1/stacks/"+e.stackID, e.tok, nil); rec.Code != http.StatusOK {
		t.Fatalf("delete stack: %d %s", rec.Code, rec.Body.String())
	}
	if got := e.compose.summary(); !strings.HasPrefix(got, "down prod-web-pr-6") {
		t.Fatalf("deleting the stack must remove its preview first, got %q", got)
	}
	if left := e.stacks(); len(left) != 1 || left["prod-web-pr-3"].ID != clashStack.ID {
		t.Fatalf("only the unrelated stack may remain: %+v", left)
	}
}

// Sources saved by earlier releases all carry "previews enabled", because the old form always sent it.
func TestV23ExistingSourcesBecomeOptInOnce(t *testing.T) {
	e := newV23Env(t, true)
	enabled := func() bool {
		var v int
		_ = e.srv.Store.QueryRow(t.Context(), `SELECT pr_preview_enabled FROM git_sources WHERE stack_id = ?`, e.stackID).Scan(&v)
		return v == 1
	}
	if err := e.srv.ApplyUpgradeDefaults(t.Context()); err != nil || enabled() {
		t.Fatalf("first start after the upgrade must switch previews off: err=%v enabled=%v", err, enabled())
	}
	e.saveSource(map[string]any{"pr_preview_enabled": true})
	if err := e.srv.ApplyUpgradeDefaults(t.Context()); err != nil || !enabled() {
		t.Fatalf("a later start must keep the user's choice: err=%v enabled=%v", err, enabled())
	}
}
