package proxy_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kingpac-dev/compose-seaport/internal/agent/proxy"
)

func TestCaddyDriverLoopbackEnforcementAndAtomicSwitch(t *testing.T) {
	// Reject non-loopback admin URLs
	if _, err := proxy.NewCaddyDriver("http://0.0.0.0:2019"); err == nil {
		t.Fatalf("expected non-loopback Caddy Admin API URL to be rejected")
	}

	var lastPayload string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/load" && r.Method == http.MethodPost {
			b, _ := io.ReadAll(r.Body)
			lastPayload = string(b)
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	drv, err := proxy.NewCaddyDriver(srv.URL)
	if err != nil {
		t.Fatalf("httptest loopback server should be accepted: %v", err)
	}
	ctx := context.Background()
	err = drv.ApplyRoute(ctx, proxy.RouteSpec{
		RouteID:       "web-prod",
		Domains:       []string{"app.example.com", "*.app.example.com"},
		UpstreamAddrs: []string{"127.0.0.1:3001"},
		EnableTLS:     true,
		ChallengeType: "dns-01",
		DNSProvider:   "cloudflare",
	})
	if err != nil {
		t.Fatalf("ApplyRoute failed: %v", err)
	}
	if !strings.Contains(lastPayload, "127.0.0.1:3001") || !strings.Contains(lastPayload, "cloudflare") {
		t.Fatalf("unexpected Caddy config payload: %s", lastPayload)
	}

	// Switch upstream atomically
	if err := drv.SwitchUpstreams(ctx, "web-prod", []string{"127.0.0.1:3002"}); err != nil {
		t.Fatalf("SwitchUpstreams failed: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(lastPayload), &parsed); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lastPayload, "127.0.0.1:3002") || strings.Contains(lastPayload, "127.0.0.1:3001") {
		t.Fatalf("expected atomic cutover to 3002, got: %s", lastPayload)
	}
}

func TestTraefikDriverDynamicYAML(t *testing.T) {
	dir := t.TempDir()
	drv, err := proxy.NewTraefikDriver(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := drv.ApplyRoute(ctx, proxy.RouteSpec{
		RouteID:       "api-prod",
		Domains:       []string{"api.example.com"},
		UpstreamAddrs: []string{"172.18.0.10:8080"},
		EnableTLS:     true,
		ChallengeType: "http-01",
		RetryAttempts: 3,
	}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "api-prod.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "172.18.0.10:8080") || !strings.Contains(string(raw), "api-prod-retry") {
		t.Fatalf("unexpected Traefik dynamic YAML:\n%s", string(raw))
	}
}
