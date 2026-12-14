package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	agentclient "github.com/kingpac-dev/compose-seaport/internal/agent/client"
	"github.com/kingpac-dev/compose-seaport/internal/agent/composeclient"
	"github.com/kingpac-dev/compose-seaport/internal/agent/engine"
	"github.com/kingpac-dev/compose-seaport/internal/agent/proxy"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/api"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/audit"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/auth"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/bridge"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/config"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/db"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/gitops"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/org"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/queue"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/tunnel"
	"github.com/kingpac-dev/compose-seaport/internal/controlplane/vault"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("load config: %v", err)
	}
	if !cfg.KEKConfigured {
		log.Printf("WARNING: SEAPORT_MASTER_KEK not set; using ephemeral development KEK (set 32-byte hex/base64 SEAPORT_MASTER_KEK for production persistence)")
	}

	store, err := db.Open(ctx, cfg.DBDriver, cfg.DBDSN)
	if err != nil {
		log.Fatalf("open database (%s): %v", cfg.DBDriver, err)
	}
	defer store.Close()

	authSvc, err := auth.NewService(store, cfg)
	if err != nil {
		log.Fatalf("init auth service: %v", err)
	}
	if err := authSvc.BootstrapAdminFromEnv(ctx); err != nil {
		log.Fatalf("bootstrap admin: %v", err)
	}

	orgSvc := org.NewService(store)
	redactor := security.NewSecretRedactor()
	vaultSvc, err := vault.NewVault(store, cfg.MasterKEK, redactor)
	if err != nil {
		log.Fatalf("init vault: %v", err)
	}

	jobQueue, err := queue.NewQueue(ctx, store, queue.Config{
		PollInterval:         250 * time.Millisecond,
		LeaseDuration:        30 * time.Second,
		PerServerConcurrency: 4,
	})
	if err != nil {
		log.Fatalf("init job queue: %v", err)
	}

	ca, err := tunnel.LoadOrCreateCA(cfg.DataDir)
	if err != nil {
		log.Fatalf("init Ed25519 internal CA: %v", err)
	}
	hub := tunnel.NewHub(store, ca)

	var eng engine.EngineAPI
	if moby, err := engine.NewMobyEngine(); err == nil {
		eng = moby
		defer moby.Close()
	} else {
		log.Printf("info: local Docker Engine not reachable (%v); Control Plane running without local socket", err)
	}

	var proxyDrv proxy.ProxyDriver
	switch cfg.DefaultProxy {
	case "traefik":
		proxyDrv, _ = proxy.NewTraefikDriver(filepath.Join(cfg.DataDir, "traefik-dynamic"))
	default:
		proxyDrv, _ = proxy.NewCaddyDriver("http://127.0.0.1:2019")
	}

	localAgent, err := agentclient.NewLocalAgent("local-node", cfg.StacksDir, cfg.ComposeRunnerPath, eng, proxyDrv)
	if err != nil {
		log.Fatalf("init local agent: %v", err)
	}

	gitSvc := gitops.NewService(store)
	auditSvc := audit.NewService(store, cfg.AllowPrivateURLs)
	bridgeSvc := bridge.NewService(store, vaultSvc, cfg.AllowPrivateURLs)

	srv := api.NewServer(cfg, store, authSvc, orgSvc, vaultSvc, jobQueue, hub, gitSvc, auditSvc, bridgeSvc, localAgent)

	// Start background job workers
	go func() {
		_ = jobQueue.StartWorkers(ctx, func(wctx context.Context, job *queue.Job) error {
			var p struct {
				StackID string `json:"stack_id"`
				Action  string `json:"action"`
			}
			_ = json.Unmarshal(job.Payload, &p)
			if p.StackID == "" {
				return nil
			}
			st, err := store.GetStack(wctx, p.StackID)
			if err != nil {
				return err
			}
			opts := composeclient.DeployOptions{
				StackDir:    st.DiskPath,
				ProjectName: st.Name,
			}
			switch p.Action {
			case "up":
				err = localAgent.Compose.Up(wctx, opts, nil)
				if err == nil {
					st.Status = "running"
					_ = store.UpsertStack(wctx, st)
				}
				return err
			case "down":
				err = localAgent.Compose.Down(wctx, opts, false)
				if err == nil {
					st.Status = "stopped"
					_ = store.UpsertStack(wctx, st)
				}
				return err
			case "pull":
				return localAgent.Compose.Pull(wctx, opts, nil)
			default:
				return nil
			}
		})
	}()

	// Start Outbound mTLS + yamux Tunnel Hub
	if cfg.TunnelAddr != "" {
		go func() {
			log.Printf("Outbound mTLS+yamux Tunnel Hub listening on %s", cfg.TunnelAddr)
			if err := hub.ListenAndServe(ctx, cfg.TunnelAddr); err != nil && ctx.Err() == nil {
				log.Printf("tunnel hub error: %v", err)
			}
		}()
	}

	httpServer := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutCtx)
	}()

	log.Printf("Compose Seaport Control Plane listening on %s (DB: %s, Stacks: %s)", cfg.HTTPAddr, cfg.DBDriver, cfg.StacksDir)
	if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("http server failed: %v", err)
	}
}
