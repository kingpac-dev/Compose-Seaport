package rollout

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kingpac-dev/compose-seaport/internal/agent/composeclient"
	"github.com/kingpac-dev/compose-seaport/internal/agent/proxy"
)

// TestDockerRolloutServesEveryRequest replaces a running container behind a real Caddy while requests keep
// coming in, and requires that none of them fails. It needs, in addition to SEAPORT_DOCKER_TESTS=1:
//   - docker with the compose plugin and SEAPORT_COMPOSE_RUNNER pointing at a built seaport-compose binary
//   - Caddy's admin API on 127.0.0.1:2019 and its HTTPS port on 127.0.0.1:443 (share Caddy's network namespace)
//   - SEAPORT_TEST_ROLLOUT_NETWORK: an existing Docker network that Caddy is attached to
func TestDockerRolloutServesEveryRequest(t *testing.T) {
	network, runner := os.Getenv("SEAPORT_TEST_ROLLOUT_NETWORK"), os.Getenv("SEAPORT_COMPOSE_RUNNER")
	if os.Getenv("SEAPORT_DOCKER_TESTS") != "1" || network == "" || runner == "" {
		t.Skip("set SEAPORT_DOCKER_TESTS=1, SEAPORT_TEST_ROLLOUT_NETWORK and SEAPORT_COMPOSE_RUNNER to run the rollout test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	defer cancel()
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	project := "sptest-" + hex.EncodeToString(b)
	stackDir := filepath.Join(t.TempDir(), project)
	if err := os.MkdirAll(stackDir, 0o750); err != nil {
		t.Fatal(err)
	}
	writeCompose := func(version, webCommand string) {
		t.Helper()
		yaml := fmt.Sprintf(`
services:
  web:
    image: nginx:alpine
    environment:
      VERSION: %s
    command: ["sh", "-c", %q]
  worker:
    image: alpine:3
    command: ["sleep", "3600"]
networks:
  default:
    external: true
    name: %s
`, version, webCommand, network)
		if err := os.WriteFile(filepath.Join(stackDir, "compose.yaml"), []byte(yaml), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	serve := `echo "$$VERSION" > /usr/share/nginx/html/index.html && exec nginx -g "daemon off;"`
	writeCompose("v1", serve)

	deployer := composeclient.NewSubprocessDeployer(runner)
	opts := composeclient.DeployOptions{StackDir: stackDir, ProjectName: project}
	logSink := func(line string) { t.Log(line) }
	t.Cleanup(func() { _ = exec.Command("docker", "compose", "-p", project, "down", "-v", "--remove-orphans").Run() })
	if err := deployer.Up(ctx, opts, logSink); err != nil {
		t.Fatalf("start stack: %v", err)
	}
	containers := DockerCLI{}
	find := func(service string) []ContainerInfo {
		t.Helper()
		all, err := containers.ProjectContainers(ctx, project)
		if err != nil {
			t.Fatal(err)
		}
		var out []ContainerInfo
		for _, c := range all {
			if c.Service == service && c.Running {
				out = append(out, c)
			}
		}
		return out
	}
	oldWeb, worker := find("web"), find("worker")
	if len(oldWeb) != 1 || len(worker) != 1 {
		t.Fatalf("expected one web and one worker container: %+v %+v", oldWeb, worker)
	}

	caddy, err := proxy.NewCaddyDriver("")
	if err != nil {
		t.Fatal(err)
	}
	domain := project + ".localhost"
	route := proxy.RouteSpec{RouteID: project, Domains: []string{domain}, UpstreamAddrs: []string{oldWeb[0].IPs[network] + ":80"}, EnableTLS: true}
	if err := caddy.ApplyRoute(ctx, route); err != nil {
		t.Fatalf("apply route: %v", err)
	}
	t.Cleanup(func() { _ = caddy.RemoveRoute(context.Background(), project) })

	client := &http.Client{
		Timeout:   5 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: domain}},
	}
	get := func() (string, error) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://127.0.0.1/", nil)
		req.Host = domain
		resp, err := client.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		return strings.TrimSpace(string(body)), nil
	}
	deadline := time.Now().Add(time.Minute)
	for {
		if body, gerr := get(); gerr == nil && body == "v1" {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("route never served v1: %q %v", body, gerr)
		}
		time.Sleep(500 * time.Millisecond)
	}

	// Constant traffic from four clients for the whole test.
	var total, failed atomic.Int64
	var mu sync.Mutex
	seen := map[string]int{}
	var firstErr error
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				body, gerr := get()
				total.Add(1)
				mu.Lock()
				if gerr != nil {
					failed.Add(1)
					if firstErr == nil {
						firstErr = gerr
					}
				} else {
					seen[body]++
				}
				mu.Unlock()
				time.Sleep(10 * time.Millisecond)
			}
		}()
	}

	live := &Live{Compose: deployer, Containers: containers, Proxy: caddy}
	writeCompose("v2", serve)
	res := live.Run(ctx, RunRequest{Options: opts, Route: route, NodeRoutes: []proxy.RouteSpec{route}, StartPeriodSec: 90, DrainSec: 3})
	for _, line := range res.Logs {
		t.Log(line)
	}
	if !res.OK || res.Mode != "zero_downtime" || len(res.NewUpstreams) != 1 || res.NewUpstreams[0] == route.UpstreamAddrs[0] {
		t.Fatalf("rollout failed: %+v", res)
	}
	newWeb := find("web")
	if len(newWeb) != 1 || newWeb[0].ID == oldWeb[0].ID {
		t.Fatalf("exactly the new web container must remain: %+v", newWeb)
	}
	// The other service is still there (it is only recreated when the pull brought a newer image for it).
	if w := find("worker"); len(w) != 1 {
		t.Fatalf("the unrouted service must keep running: %+v", w)
	}

	// A later plain "up" must find nothing to do: the stack matches the compose file.
	if err := deployer.Up(ctx, opts, logSink); err != nil {
		t.Fatal(err)
	}
	if again := find("web"); len(again) != 1 || again[0].ID != newWeb[0].ID {
		t.Fatalf("a plain up after the rollout recreated the service: %+v", again)
	}

	// A new version that never gets healthy must leave the running one in place.
	route.UpstreamAddrs = res.NewUpstreams
	writeCompose("v3", `echo "v3 refuses to serve"; exec sleep 3600`)
	bad := live.Run(ctx, RunRequest{Options: opts, Route: route, NodeRoutes: []proxy.RouteSpec{route}, StartPeriodSec: 8, DrainSec: 3})
	if bad.OK || !strings.Contains(bad.Error, "healthcheck") || !strings.Contains(strings.Join(bad.Logs, "\n"), "v3 refuses to serve") {
		t.Fatalf("a broken version must fail the health gate and leave its output in the log: %+v", bad)
	}
	if still := find("web"); len(still) != 1 || still[0].ID != newWeb[0].ID {
		t.Fatalf("the healthy container must keep running alone: %+v", still)
	}
	time.Sleep(time.Second)
	close(stop)
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	t.Logf("requests: %d, failed: %d, by version: %v", total.Load(), failed.Load(), seen)
	if failed.Load() != 0 {
		t.Fatalf("%d of %d requests failed during the rollout (first: %v)", failed.Load(), total.Load(), firstErr)
	}
	if seen["v1"] == 0 || seen["v2"] == 0 || seen["v3"] != 0 {
		t.Fatalf("traffic must move from v1 to v2 and never reach v3: %v", seen)
	}
	if body, gerr := get(); gerr != nil || body != "v2" {
		t.Fatalf("after everything v2 must serve: %q %v", body, gerr)
	}
}
