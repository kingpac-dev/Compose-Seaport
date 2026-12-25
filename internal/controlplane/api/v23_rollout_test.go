package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/kingpac-dev/compose-seaport/internal/agent/rollout"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/queue"
)

func TestV23RolloutSwitchesTheProxyRouteOrFailsBeforeChangingAnything(t *testing.T) {
	e := newV23Env(t, false)
	rolloutJob := func() (*queue.Job, error) {
		rec := v22Do(t, e.h, http.MethodPost, "/api/v1/stacks/"+e.stackID+"/action", e.tok, map[string]string{"action": "rollout"})
		var job queue.Job
		if rec.Code != http.StatusAccepted || json.Unmarshal(rec.Body.Bytes(), &job) != nil {
			t.Fatalf("queue rollout: %d %s", rec.Code, rec.Body.String())
		}
		e.compose.calls = nil
		return &job, e.srv.ExecuteJob(t.Context(), &job)
	}

	// Without a proxy route there is no traffic to switch: the rollout must fail instead of restarting the stack.
	job, err := rolloutJob()
	if job.MaxAttempts != 1 {
		t.Fatalf("a rollout must not be retried blindly, max_attempts=%d", job.MaxAttempts)
	}
	if err == nil || !strings.Contains(err.Error(), "no reverse proxy route") || len(e.compose.calls) != 0 {
		t.Fatalf("rollout without a route must fail without touching containers: err=%v calls=%q", err, e.compose.summary())
	}
	if status, _ := e.lastDeployment(e.stackID); status != "failed" {
		t.Fatalf("deployment must be recorded as failed, got %q", status)
	}

	// With a route the node performs the rollout and the new upstream address is saved for the next proxy restart.
	if rec := v22Do(t, e.h, http.MethodPost, "/api/v1/proxy/routes", e.tok, map[string]any{
		"stack_id": e.stackID, "domains": []string{"shop.example.com"}, "upstream_addrs": []string{"172.20.0.5:8080"}, "health_path": "/healthz",
	}); rec.Code != http.StatusCreated {
		t.Fatalf("create route: %d %s", rec.Code, rec.Body.String())
	}
	var got rollout.RunRequest
	e.srv.LocalAgent.Rollout = func(_ context.Context, req rollout.RunRequest) rollout.RunResult {
		got = req
		return rollout.RunResult{OK: true, Mode: "zero_downtime", Service: "web", NewUpstreams: []string{"172.20.0.9:8080"}, Logs: []string{"[traffic_cutover ok] 100% traffic switched to v2"}}
	}
	if _, err := rolloutJob(); err != nil {
		t.Fatalf("rollout failed: %v", err)
	}
	if got.Route.RouteID != "prod-web" || got.Route.UpstreamAddrs[0] != "172.20.0.5:8080" || got.Route.HealthCheckPath != "/healthz" || len(got.NodeRoutes) != 1 {
		t.Fatalf("the node must receive the stack's route and all routes of the node: %+v", got)
	}
	if got.Options.ProjectName != "prod-web" || got.Options.ExtraEnv["PROD_DB_PASSWORD"] != "vault-prod-secret" {
		t.Fatalf("rollout must deploy with the stack's vault secrets: %+v", got.Options)
	}
	var upstreams string
	_ = e.srv.Store.QueryRow(t.Context(), `SELECT upstream_addrs_json FROM proxy_routes WHERE stack_id = ?`, e.stackID).Scan(&upstreams)
	if upstreams != `["172.20.0.9:8080"]` {
		t.Fatalf("new upstream must be saved, got %s", upstreams)
	}
	if status, logs := e.lastDeployment(e.stackID); status != "completed" || !strings.Contains(logs, "traffic switched") || e.stacks()["prod-web"].Status != "running" {
		t.Fatalf("successful rollout must be recorded with the node's log: %s %q", status, logs)
	}

	// A failure on the node fails the job and leaves the saved route alone.
	e.srv.LocalAgent.Rollout = func(context.Context, rollout.RunRequest) rollout.RunResult {
		return rollout.RunResult{Error: "v2 failed healthcheck gate; auto-rolled back to v1", Logs: []string{"[rollback ok] v1 continues serving"}}
	}
	if _, err := rolloutJob(); err == nil || !strings.Contains(err.Error(), "healthcheck gate") {
		t.Fatalf("node failure must fail the job, got %v", err)
	}
	_ = e.srv.Store.QueryRow(t.Context(), `SELECT upstream_addrs_json FROM proxy_routes WHERE stack_id = ?`, e.stackID).Scan(&upstreams)
	if status, logs := e.lastDeployment(e.stackID); status != "failed" || !strings.Contains(logs, "v1 continues serving") || upstreams != `["172.20.0.9:8080"]` {
		t.Fatalf("failed rollout must keep the route and the log: %s %q %s", status, logs, upstreams)
	}
}
