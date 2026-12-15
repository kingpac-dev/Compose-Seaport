package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/kingpac-dev/compose-seaport/internal/agent/client"
	"github.com/kingpac-dev/compose-seaport/internal/agent/engine"
	"github.com/kingpac-dev/compose-seaport/internal/agent/proxy"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/tunnel"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dataDir := getenv("SEAPORT_AGENT_DATA_DIR", defaultAgentDataDir())
	stacksDir := getenv("SEAPORT_STACKS_DIR", defaultStacksDir())
	controlURL := os.Getenv("SEAPORT_CONTROL_URL")
	joinToken := os.Getenv("SEAPORT_JOIN_TOKEN")
	tunnelAddr := os.Getenv("SEAPORT_TUNNEL_ADDR")
	proxyKind := getenv("SEAPORT_PROXY_DRIVER", "caddy")

	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		log.Fatalf("mkdir agent data dir: %v", err)
	}

	creds, err := loadOrEnroll(ctx, dataDir, controlURL, joinToken, tunnelAddr)
	if err != nil {
		log.Fatalf("agent enrollment/credentials error: %v", err)
	}

	var eng engine.EngineAPI
	if moby, err := engine.NewMobyEngine(); err == nil {
		eng = moby
		defer moby.Close()
	} else {
		log.Printf("warning: docker engine client unavailable at startup (%v); running in degraded mode", err)
	}

	var drv proxy.ProxyDriver
	switch proxyKind {
	case "traefik":
		drv, _ = proxy.NewTraefikDriver(filepath.Join(dataDir, "traefik-dynamic"))
	default:
		drv, _ = proxy.NewCaddyDriver(getenv("SEAPORT_CADDY_ADMIN", "http://127.0.0.1:2019"))
	}

	localAgent, err := client.NewLocalAgent(creds.NodeID, stacksDir, os.Getenv("SEAPORT_COMPOSE_RUNNER"), eng, drv)
	if err != nil {
		log.Fatalf("init local agent: %v", err)
	}

	log.Printf("Compose Seaport Host Agent (%s) dialing outbound mTLS+yamux to %s", creds.NodeID, creds.TunnelAddr)
	if err := client.RunOutboundLoop(ctx, client.OutboundDialConfig{
		TunnelAddr:    creds.TunnelAddr,
		CACertPEM:     []byte(creds.CACertPEM),
		ClientCertPEM: []byte(creds.ClientCertPEM),
		ClientKeyPEM:  []byte(creds.ClientKeyPEM),
		Agent:         localAgent,
		OnConnected: func() {
			log.Printf("mTLS+yamux tunnel connected to Control Plane")
		},
	}); err != nil && ctx.Err() == nil {
		log.Fatalf("outbound agent stopped: %v", err)
	}
}

func loadOrEnroll(ctx context.Context, dataDir, controlURL, joinToken, tunnelOverride string) (*tunnel.AgentEnrollResult, error) {
	credFile := filepath.Join(dataDir, "agent-creds.json")
	if raw, err := os.ReadFile(credFile); err == nil {
		var creds tunnel.AgentEnrollResult
		if json.Unmarshal(raw, &creds) == nil && creds.NodeID != "" && creds.ClientCertPEM != "" {
			if tunnelOverride != "" {
				creds.TunnelAddr = tunnelOverride
			}
			return &creds, nil
		}
	}
	controlURL = strings.TrimRight(strings.TrimSpace(controlURL), "/")
	if controlURL == "" || joinToken == "" {
		return nil, fmt.Errorf("agent not enrolled; set SEAPORT_CONTROL_URL and SEAPORT_JOIN_TOKEN")
	}
	payload, _ := json.Marshal(map[string]string{"token": joinToken})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, controlURL+"/api/v1/agent/enroll", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	hc := &http.Client{Timeout: 15 * time.Second}
	if strings.EqualFold(os.Getenv("SEAPORT_INSECURE_TLS"), "true") {
		hc.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("enroll request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("enroll rejected with HTTP %d", resp.StatusCode)
	}
	var creds tunnel.AgentEnrollResult
	if err := json.NewDecoder(resp.Body).Decode(&creds); err != nil {
		return nil, err
	}
	if tunnelOverride != "" {
		creds.TunnelAddr = tunnelOverride
	}
	raw, _ := json.MarshalIndent(creds, "", "  ")
	_ = os.WriteFile(credFile, raw, 0o600)
	return &creds, nil
}

func defaultAgentDataDir() string {
	if runtime.GOOS == "windows" {
		return "./data/agent"
	}
	return "/var/lib/seaport-agent"
}

func defaultStacksDir() string {
	if runtime.GOOS == "windows" {
		return "./data/stacks"
	}
	return "/opt/stacks"
}

func getenv(k, fb string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return fb
}
