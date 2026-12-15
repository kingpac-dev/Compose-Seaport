package client

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/kingpac-dev/compose-seaport/internal/agent/composeclient"
	"github.com/kingpac-dev/compose-seaport/internal/agent/engine"
	"github.com/kingpac-dev/compose-seaport/internal/agent/hostops"
	"github.com/kingpac-dev/compose-seaport/internal/agent/proxy"
	"github.com/kingpac-dev/compose-seaport/internal/agent/securefs"
	"github.com/kingpac-dev/compose-seaport/pkg/rpc"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

// LocalAgent implements Agent operations directly in-process (Single-Node) or inside seaport-agent.
type LocalAgent struct {
	NodeID   string
	FS       *securefs.Manager
	Compose  composeclient.ComposeDeployer
	Engine   engine.EngineAPI
	Proxy    proxy.ProxyDriver
	CgroupFS string
}

func NewLocalAgent(nodeID, stacksDir, runnerBin string, eng engine.EngineAPI, drv proxy.ProxyDriver) (*LocalAgent, error) {
	fsMgr, err := securefs.NewManager(stacksDir)
	if err != nil {
		return nil, err
	}
	return &LocalAgent{
		NodeID:  nodeID,
		FS:      fsMgr,
		Compose: composeclient.NewSubprocessDeployer(runnerBin),
		Engine:  eng,
		Proxy:   drv,
	}, nil
}

// HandleRPC dispatches a typed JSON-RPC 2.0 request to the local agent subsystems.
func (a *LocalAgent) HandleRPC(ctx context.Context, method string, rawParams json.RawMessage) (any, error) {
	switch method {
	case "ping":
		res := map[string]any{"node_id": a.NodeID, "host": hostops.HostSummary()}
		if a.Engine != nil {
			if apiVer, err := a.Engine.Ping(ctx); err == nil {
				res["docker_api_version"] = apiVer
			}
		}
		return res, nil

	case "fs.scan_stacks":
		return a.FS.ScanDiskStacks()

	case "fs.read_stack":
		var p struct {
			Project string `json:"project"`
			Stack   string `json:"stack"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		files, diskPath, err := a.FS.ReadStackFiles(p.Project, p.Stack)
		if err != nil {
			return nil, err
		}
		return map[string]any{"files": files, "disk_path": diskPath}, nil

	case "fs.write_stack":
		var p struct {
			Project string           `json:"project"`
			Stack   string           `json:"stack"`
			Files   types.StackFiles `json:"files"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		diskPath, err := a.FS.WriteStackFiles(p.Project, p.Stack, p.Files)
		if err != nil {
			return nil, err
		}
		return map[string]string{"disk_path": diskPath}, nil

	case "fs.delete_stack":
		var p struct {
			Project   string `json:"project"`
			Stack     string `json:"stack"`
			RemoveDir bool   `json:"remove_dir"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		return map[string]string{"status": "deleted"}, a.FS.DeleteStackFiles(p.Project, p.Stack, p.RemoveDir)

	case "compose.config_resolved":
		var opts composeclient.DeployOptions
		if err := json.Unmarshal(rawParams, &opts); err != nil {
			return nil, err
		}
		return a.Compose.ConfigResolved(ctx, opts)

	case "compose.up":
		var opts composeclient.DeployOptions
		if err := json.Unmarshal(rawParams, &opts); err != nil {
			return nil, err
		}
		var lines []string
		err := a.Compose.Up(ctx, opts, func(line string) { lines = append(lines, line) })
		return map[string]any{"logs": lines}, err

	case "compose.down":
		var p struct {
			Options       composeclient.DeployOptions `json:"options"`
			RemoveVolumes bool                        `json:"remove_volumes"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		return map[string]string{"status": "down"}, a.Compose.Down(ctx, p.Options, p.RemoveVolumes)

	case "docker.containers":
		if a.Engine == nil {
			return []types.ContainerSummary{}, nil
		}
		return a.Engine.ListContainers(ctx, true)

	case "docker.container_action":
		if a.Engine == nil {
			return nil, fmt.Errorf("docker engine unavailable")
		}
		var p struct {
			ID     string `json:"id"`
			Action string `json:"action"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		switch p.Action {
		case "start":
			return map[string]string{"status": "ok"}, a.Engine.StartContainer(ctx, p.ID)
		case "stop":
			return map[string]string{"status": "ok"}, a.Engine.StopContainer(ctx, p.ID)
		case "restart":
			return map[string]string{"status": "ok"}, a.Engine.RestartContainer(ctx, p.ID)
		case "remove":
			return map[string]string{"status": "ok"}, a.Engine.RemoveContainer(ctx, p.ID, true)
		default:
			return nil, fmt.Errorf("unsupported action %q", p.Action)
		}

	case "docker.images":
		if a.Engine == nil {
			return []types.ImageSummary{}, nil
		}
		return a.Engine.ListImages(ctx)

	case "docker.image_pull":
		if a.Engine == nil {
			return nil, fmt.Errorf("docker engine unavailable")
		}
		var p struct {
			Image string `json:"image"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		return map[string]string{"status": "pulled"}, a.Engine.PullImage(ctx, p.Image)

	case "docker.image_remove":
		if a.Engine == nil {
			return nil, fmt.Errorf("docker engine unavailable")
		}
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		return map[string]string{"status": "removed"}, a.Engine.RemoveImage(ctx, p.ID, true)

	case "docker.volumes":
		if a.Engine == nil {
			return []types.VolumeSummary{}, nil
		}
		return a.Engine.ListVolumes(ctx)

	case "docker.volume_create":
		if a.Engine == nil {
			return nil, fmt.Errorf("docker engine unavailable")
		}
		var p struct {
			Name   string `json:"name"`
			Driver string `json:"driver"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		return a.Engine.CreateVolume(ctx, p.Name, p.Driver)

	case "docker.volume_remove":
		if a.Engine == nil {
			return nil, fmt.Errorf("docker engine unavailable")
		}
		var p struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		return map[string]string{"status": "removed"}, a.Engine.RemoveVolume(ctx, p.Name, false)

	case "docker.networks":
		if a.Engine == nil {
			return []types.NetworkSummary{}, nil
		}
		return a.Engine.ListNetworks(ctx)

	case "docker.network_create":
		if a.Engine == nil {
			return nil, fmt.Errorf("docker engine unavailable")
		}
		var p struct {
			Name     string `json:"name"`
			Driver   string `json:"driver"`
			Internal bool   `json:"internal"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		id, err := a.Engine.CreateNetwork(ctx, p.Name, p.Driver, p.Internal)
		return map[string]any{"id": id, "name": p.Name, "internal": p.Internal}, err

	case "docker.network_remove":
		if a.Engine == nil {
			return nil, fmt.Errorf("docker engine unavailable")
		}
		var p struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(rawParams, &p); err != nil {
			return nil, err
		}
		return map[string]string{"status": "removed"}, a.Engine.RemoveNetwork(ctx, p.ID)

	case "docker.discover_cli_stacks":
		if a.Engine == nil {
			return []types.Stack{}, nil
		}
		return a.Engine.DiscoverCLIStacks(ctx)

	case "telemetry.sample":
		return hostops.ReadCgroupsV2Metrics(a.NodeID, "", a.CgroupFS), nil

	case "proxy.apply_route":
		if a.Proxy == nil {
			return nil, fmt.Errorf("no proxy driver configured on node")
		}
		var spec proxy.RouteSpec
		if err := json.Unmarshal(rawParams, &spec); err != nil {
			return nil, err
		}
		return map[string]string{"status": "applied"}, a.Proxy.ApplyRoute(ctx, spec)

	default:
		return nil, fmt.Errorf("unknown agent rpc method %q", method)
	}
}

// ComputeBackoffJitter calculates Exponential Backoff with Full Jitter:
//   delay = random(0, min(Cap, Base * 2^attempt))
// Spec defaults: Base = 500ms, Cap = 30s.
func ComputeBackoffJitter(attempt int, base, capDur time.Duration) time.Duration {
	if base <= 0 {
		base = 500 * time.Millisecond
	}
	if capDur <= 0 {
		capDur = 30 * time.Second
	}
	if attempt < 0 {
		attempt = 0
	}
	if attempt > 10 {
		attempt = 10
	}
	maxDur := base << uint(attempt)
	if maxDur > capDur || maxDur <= 0 {
		maxDur = capDur
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(maxDur)+1))
	if err != nil {
		return maxDur / 2
	}
	return time.Duration(n.Int64())
}

// OutboundDialConfig configures mTLS + yamux outbound dialer.
type OutboundDialConfig struct {
	TunnelAddr    string
	ServerName    string
	CACertPEM     []byte
	ClientCertPEM []byte
	ClientKeyPEM  []byte
	Agent         *LocalAgent
	OnConnected   func()
}

// RunOutboundLoop maintains a persistent mTLS + yamux connection to the Control Plane Hub,
// serving incoming multiplexed streams and reconnecting with Exponential Backoff + Full Jitter.
func RunOutboundLoop(ctx context.Context, cfg OutboundDialConfig) error {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(cfg.CACertPEM) {
		return fmt.Errorf("invalid CA cert PEM")
	}
	cert, err := tls.X509KeyPair(cfg.ClientCertPEM, cfg.ClientKeyPEM)
	if err != nil {
		return fmt.Errorf("load client mTLS cert: %w", err)
	}
	serverName := cfg.ServerName
	if serverName == "" {
		host, _, _ := net.SplitHostPort(cfg.TunnelAddr)
		serverName = host
	}
	tlsCfg := &tls.Config{
		MinVersion:   tls.VersionTLS13,
		RootCAs:      pool,
		Certificates: []tls.Certificate{cert},
		ServerName:   serverName,
	}

	attempt := 0
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := connectAndServeOnce(ctx, cfg, tlsCfg, &attempt)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		_ = err
		delay := ComputeBackoffJitter(attempt, 500*time.Millisecond, 30*time.Second)
		attempt++
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

func connectAndServeOnce(ctx context.Context, cfg OutboundDialConfig, tlsCfg *tls.Config, attempt *int) error {
	dialer := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: 10 * time.Second},
		Config:    tlsCfg,
	}
	conn, err := dialer.DialContext(ctx, "tcp", cfg.TunnelAddr)
	if err != nil {
		return err
	}
	defer conn.Close()

	ycfg := yamux.DefaultConfig()
	ycfg.EnableKeepAlive = true
	ycfg.KeepAliveInterval = 15 * time.Second
	ycfg.ConnectionWriteTimeout = 45 * time.Second

	sess, err := yamux.Client(conn, ycfg)
	if err != nil {
		return err
	}
	defer sess.Close()

	*attempt = 0
	if cfg.OnConnected != nil {
		cfg.OnConnected()
	}

	go func() {
		<-ctx.Done()
		_ = sess.Close()
	}()

	for {
		stream, err := sess.AcceptStream()
		if err != nil {
			return err
		}
		go serveAgentStream(ctx, cfg.Agent, stream)
	}
}

func serveAgentStream(ctx context.Context, agent *LocalAgent, stream net.Conn) {
	defer stream.Close()
	reader := bufio.NewReaderSize(stream, 2<<20)
	line, err := rpc.ReadLine(reader)
	if err != nil && err != io.EOF {
		return
	}
	if len(line) == 0 {
		return
	}
	var req rpc.Request
	if err := json.Unmarshal(line, &req); err != nil {
		_ = rpc.WriteLine(nil, stream, rpc.Response{
			JSONRPC: "2.0",
			Error:   &rpc.RPCError{Code: -32700, Message: err.Error()},
		})
		return
	}
	res, callErr := agent.HandleRPC(ctx, req.Method, req.Params)
	if callErr != nil {
		_ = rpc.WriteLine(nil, stream, rpc.Response{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpc.RPCError{Code: -32000, Message: callErr.Error()},
		})
		return
	}
	rawRes, _ := json.Marshal(res)
	_ = rpc.WriteLine(nil, stream, rpc.Response{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result:  rawRes,
	})
}
