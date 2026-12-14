package integration_test

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kingpac-dev/compose-seaport/internal/agent/proxy"
	"github.com/kingpac-dev/compose-seaport/internal/agent/rollout"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

// atomicTestProxy simulates Caddy v2 atomic upstream switching in-process for real HTTP load verification.
type atomicTestProxy struct {
	mu       sync.RWMutex
	upstream *url.URL
	server   *httptest.Server
}

func newAtomicTestProxy(initialAddr string) *atomicTestProxy {
	u, _ := url.Parse("http://" + initialAddr)
	p := &atomicTestProxy{upstream: u}
	p.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.RLock()
		target := p.upstream
		p.mu.RUnlock()
		rp := httputil.NewSingleHostReverseProxy(target)
		rp.ServeHTTP(w, r)
	}))
	return p
}

func (p *atomicTestProxy) Name() string { return "test-caddy" }
func (p *atomicTestProxy) ApplyRoute(_ context.Context, spec proxy.RouteSpec) error {
	return p.SwitchUpstreams(context.Background(), spec.RouteID, spec.UpstreamAddrs)
}
func (p *atomicTestProxy) SwitchUpstreams(_ context.Context, _ string, newAddrs []string) error {
	u, err := url.Parse("http://" + newAddrs[0])
	if err != nil {
		return err
	}
	p.mu.Lock()
	p.upstream = u
	p.mu.Unlock()
	return nil
}
func (p *atomicTestProxy) RemoveRoute(_ context.Context, _ string) error { return nil }
func (p *atomicTestProxy) HealthCheck(_ context.Context) error           { return nil }
func (p *atomicTestProxy) Close()                                        { p.server.Close() }

type mockRolloutBackend struct {
	v2Healthy bool
	v2Server  *httptest.Server
	v1Stopped atomic.Bool
	v2Stopped atomic.Bool
}

func (b *mockRolloutBackend) StartV2Replica(_ context.Context, _ string) (string, string, error) {
	b.v2Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			if !b.v2Healthy {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
			return
		}
		_, _ = w.Write([]byte("v2"))
	}))
	u, _ := url.Parse(b.v2Server.URL)
	return "ctr-v2", u.Host, nil
}

func (b *mockRolloutBackend) CheckHealth(_ context.Context, _, v2Addr string) (bool, error) {
	resp, err := http.Get("http://" + v2Addr + "/healthz")
	if err != nil {
		return false, err
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK, nil
}

func (b *mockRolloutBackend) StopAndRemove(_ context.Context, containerID string) error {
	if containerID == "ctr-v1" {
		b.v1Stopped.Store(true)
	}
	if containerID == "ctr-v2" {
		b.v2Stopped.Store(true)
		if b.v2Server != nil {
			b.v2Server.Close()
		}
	}
	return nil
}

func TestZeroDowntimeRollingUpdateAt10ReqPerSec(t *testing.T) {
	v1Server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("v1"))
	}))
	defer v1Server.Close()
	v1URL, _ := url.Parse(v1Server.URL)

	px := newAtomicTestProxy(v1URL.Host)
	defer px.Close()

	backend := &mockRolloutBackend{v2Healthy: true}
	defer func() {
		if backend.v2Server != nil {
			backend.v2Server.Close()
		}
	}()
	ctrl := rollout.NewController(px, backend)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Drive 10 req/s continuous traffic across v1 -> v2 cutover
	var totalReqs, failedReqs, sawV1, sawV2 atomic.Int64
	loadDone := make(chan struct{})
	go func() {
		defer close(loadDone)
		ticker := time.NewTicker(100 * time.Millisecond) // 10 req/s
		defer ticker.Stop()
		client := &http.Client{Timeout: 2 * time.Second}
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				totalReqs.Add(1)
				resp, err := client.Get(px.server.URL)
				if err != nil {
					failedReqs.Add(1)
					continue
				}
				body, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				if resp.StatusCode != 200 {
					failedReqs.Add(1)
					continue
				}
				if string(body) == "v1" {
					sawV1.Add(1)
				} else if string(body) == "v2" {
					sawV2.Add(1)
				}
			}
		}
	}()

	time.Sleep(350 * time.Millisecond)

	var events []types.RolloutEvent
	err := ctrl.Execute(ctx, rollout.RolloutSpec{
		StackID:          "web-prod",
		RouteID:          "web-prod",
		OldContainerID:   "ctr-v1",
		ComposeYAML:      "services:\n  web:\n    image: app:v2\n",
		StartPeriod:      2 * time.Second,
		HealthPollEvery:  50 * time.Millisecond,
		DrainGracePeriod: 200 * time.Millisecond,
	}, func(ev types.RolloutEvent) {
		events = append(events, ev)
	})
	if err != nil {
		t.Fatalf("rolling update failed: %v", err)
	}

	time.Sleep(350 * time.Millisecond)
	cancel()
	<-loadDone

	if failedReqs.Load() != 0 {
		t.Fatalf("EXPECTED 0 FAILED REQUESTS at 10 req/s, got %d/%d failed", failedReqs.Load(), totalReqs.Load())
	}
	if sawV1.Load() == 0 || sawV2.Load() == 0 {
		t.Fatalf("expected traffic to hit both v1 (%d) and v2 (%d)", sawV1.Load(), sawV2.Load())
	}
	if !backend.v1Stopped.Load() {
		t.Fatalf("expected v1 container to be stopped after drain")
	}
	_ = fmt.Sprintf("verified %d reqs, 0 failures", totalReqs.Load())
}

func TestAutoRollbackWhenV2FailsHealthcheck(t *testing.T) {
	v1Server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("v1"))
	}))
	defer v1Server.Close()
	v1URL, _ := url.Parse(v1Server.URL)

	px := newAtomicTestProxy(v1URL.Host)
	defer px.Close()

	backend := &mockRolloutBackend{v2Healthy: false}
	ctrl := rollout.NewController(px, backend)

	err := ctrl.Execute(context.Background(), rollout.RolloutSpec{
		StackID:          "web-prod",
		RouteID:          "web-prod",
		OldContainerID:   "ctr-v1",
		StartPeriod:      250 * time.Millisecond,
		HealthPollEvery:  40 * time.Millisecond,
		DrainGracePeriod: 50 * time.Millisecond,
	}, nil)
	if err == nil {
		t.Fatalf("expected rollout to fail and auto-rollback when v2 is unhealthy")
	}
	if !backend.v2Stopped.Load() {
		t.Fatalf("expected unhealthy v2 to be stopped & removed")
	}
	if backend.v1Stopped.Load() {
		t.Fatalf("v1 MUST NOT be stopped during auto-rollback")
	}
	resp, gerr := http.Get(px.server.URL)
	if gerr != nil {
		t.Fatal(gerr)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "v1" {
		t.Fatalf("expected v1 to still serve 100%% traffic, got %q", string(body))
	}
}
