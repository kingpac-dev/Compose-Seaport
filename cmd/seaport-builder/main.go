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
	"github.com/kingpac-dev/compose-seaport/internal/builder/pipeline"
	"github.com/kingpac-dev/compose-seaport/internal/builder/scanner"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/tunnel"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if len(os.Args) > 1 && os.Args[1] == "build-once" {
		var req pipeline.BuildRequest
		if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
			log.Fatalf("decode build request: %v", err)
		}
		res, err := pipeline.Execute(ctx, req, security.NewSecretRedactor(), func(line string) {
			log.Println(line)
		})
		if err != nil {
			log.Fatalf("build failed: %v", err)
		}
		if req.ImageTag != "" {
			scanRep, _ := scanner.ScanImage(ctx, req.ImageTag)
			_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"build": res, "scan": scanRep})
			return
		}
		_ = json.NewEncoder(os.Stdout).Encode(res)
		return
	}

	dataDir := getenv("SEAPORT_BUILDER_DATA_DIR", defaultBuilderDataDir())
	stacksDir := getenv("SEAPORT_STACKS_DIR", filepath.Join(dataDir, "stacks"))
	controlURL := os.Getenv("SEAPORT_CONTROL_URL")
	joinToken := os.Getenv("SEAPORT_JOIN_TOKEN")
	tunnelAddr := os.Getenv("SEAPORT_TUNNEL_ADDR")

	_ = os.MkdirAll(dataDir, 0o700)
	_ = os.MkdirAll(stacksDir, 0o750)

	creds, err := loadOrEnrollBuilder(ctx, dataDir, controlURL, joinToken, tunnelAddr)
	if err != nil {
		log.Printf("Compose Seaport Dedicated Build Agent running standalone (%v); pass build-once or set SEAPORT_CONTROL_URL + SEAPORT_JOIN_TOKEN to connect Zone 3 tunnel", err)
		<-ctx.Done()
		return
	}

	localAgent, err := client.NewLocalAgent(creds.NodeID, stacksDir, "", nil, nil)
	if err != nil {
		log.Fatalf("init builder agent: %v", err)
	}

	log.Printf("Compose Seaport Zone 3 Build Agent (%s) dialing outbound mTLS+yamux to %s", creds.NodeID, creds.TunnelAddr)
	if err := client.RunOutboundLoop(ctx, client.OutboundDialConfig{
		TunnelAddr:    creds.TunnelAddr,
		CACertPEM:     []byte(creds.CACertPEM),
		ClientCertPEM: []byte(creds.ClientCertPEM),
		ClientKeyPEM:  []byte(creds.ClientKeyPEM),
		Agent:         localAgent,
		OnConnected: func() {
			log.Printf("Zone 3 Build Agent mTLS+yamux tunnel connected to Control Plane")
		},
	}); err != nil && ctx.Err() == nil {
		log.Fatalf("builder agent stopped: %v", err)
	}
}

func loadOrEnrollBuilder(ctx context.Context, dataDir, controlURL, joinToken, tunnelOverride string) (*tunnel.AgentEnrollResult, error) {
	credFile := filepath.Join(dataDir, "builder-creds.json")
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
		return nil, fmt.Errorf("not enrolled")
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
	out, _ := json.MarshalIndent(creds, "", "  ")
	if err := os.WriteFile(credFile, out, 0o600); err != nil {
		return nil, err
	}
	return &creds, nil
}

func defaultBuilderDataDir() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(os.Getenv("ProgramData"), "ComposeSeaport", "builder")
	}
	return "/var/lib/seaport-builder"
}

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
