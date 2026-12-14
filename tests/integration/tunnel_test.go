package integration_test

import (
	"context"
	"testing"
	"time"

	agentclient "github.com/kingpac-dev/compose-seaport/internal/agent/client"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/tunnel"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

func TestOutboundMTLSYamuxTunnelAndBackoffJitter(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	store, err := db.Open(ctx, "sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	org := &types.Organization{Name: "Test Org", Slug: "test-org"}
	if err := store.CreateOrganization(ctx, org); err != nil {
		t.Fatal(err)
	}

	ca, err := tunnel.LoadOrCreateCA(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	hub := tunnel.NewHub(store, ca)
	go func() {
		_ = hub.ListenAndServe(ctx, "127.0.0.1:0")
	}()

	var addr string
	for i := 0; i < 40; i++ {
		addr = hub.Addr()
		if addr != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if addr == "" {
		t.Fatalf("tunnel hub failed to bind listener")
	}

	joinTok, err := hub.CreateJoinToken(ctx, org.ID, "edge-node-1", "runtime", "https://cp.example.com")
	if err != nil {
		t.Fatal(err)
	}
	creds, err := hub.EnrollAgent(ctx, joinTok.RawToken, addr)
	if err != nil {
		t.Fatal(err)
	}
	// One-time token reuse must fail
	if _, err := hub.EnrollAgent(ctx, joinTok.RawToken, addr); err == nil {
		t.Fatalf("expected one-time join token reuse to be rejected")
	}

	stacksDir := t.TempDir()
	localAgent, err := agentclient.NewLocalAgent(creds.NodeID, stacksDir, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	connected := make(chan struct{})
	go func() {
		_ = agentclient.RunOutboundLoop(ctx, agentclient.OutboundDialConfig{
			TunnelAddr:    creds.TunnelAddr,
			ServerName:    "localhost",
			CACertPEM:     []byte(creds.CACertPEM),
			ClientCertPEM: []byte(creds.ClientCertPEM),
			ClientKeyPEM:  []byte(creds.ClientKeyPEM),
			Agent:         localAgent,
			OnConnected: func() {
				select {
				case <-connected:
				default:
					close(connected)
				}
			},
		})
	}()

	select {
	case <-connected:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for outbound mTLS+yamux connection")
	}
	for i := 0; i < 100 && !hub.IsConnected(creds.NodeID); i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if !hub.IsConnected(creds.NodeID) {
		t.Fatalf("hub did not register node %s session in time", creds.NodeID)
	}

	// Verify multiplexed RPC write_stack -> read_stack over mTLS + yamux
	var writeOut map[string]string
	err = hub.CallRPC(ctx, creds.NodeID, "fs.write_stack", map[string]any{
		"project": "prod",
		"stack":   "api",
		"files": types.StackFiles{
			ComposeFilename: "compose.yaml",
			ComposeYAML:     "services:\n  api:\n    image: alpine:3.20\n",
		},
	}, &writeOut)
	if err != nil {
		t.Fatalf("hub.CallRPC fs.write_stack failed: %v", err)
	}

	var scanOut []map[string]any
	if err := hub.CallRPC(ctx, creds.NodeID, "fs.scan_stacks", struct{}{}, &scanOut); err != nil {
		t.Fatalf("hub.CallRPC fs.scan_stacks failed: %v", err)
	}
	if len(scanOut) != 1 {
		t.Fatalf("expected 1 stack scanned via tunnel, got %+v", scanOut)
	}

	// Verify Full Jitter Backoff bounds
	for attempt := 0; attempt < 6; attempt++ {
		d := agentclient.ComputeBackoffJitter(attempt, 500*time.Millisecond, 30*time.Second)
		if d < 0 || d > 30*time.Second {
			t.Fatalf("backoff jitter out of bounds: %v", d)
		}
	}
}
