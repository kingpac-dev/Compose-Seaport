package composeclient

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/kingpac-dev/compose-seaport/pkg/rpc"
	"github.com/kingpac-dev/compose-seaport/pkg/security"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
	"gopkg.in/yaml.v3"
)

// DeployOptions describes parameters for Compose lifecycle actions.
type DeployOptions struct {
	StackDir       string            `json:"stack_dir"`
	ProjectName    string            `json:"project_name"`
	ComposeFiles   []string          `json:"compose_files"`
	EnvFiles       []string          `json:"env_files"`
	PullPolicy     string            `json:"pull_policy"` // always, missing, never
	RemoveOrphans  bool              `json:"remove_orphans"`
	ScaleOverrides map[string]int    `json:"scale_overrides,omitempty"`
	ExtraEnv       map[string]string `json:"extra_env,omitempty"`
	// IsolateEnv runs docker compose with only the allowlisted host variables (pull request previews).
	IsolateEnv bool `json:"isolate_env,omitempty"`
	// ProjectOnly makes Down address the project by name alone, using container labels instead of stack files.
	ProjectOnly bool `json:"project_only,omitempty"`
	// Services limits Up to the named services; NoDeps and NoRecreate map to the flags of the same name.
	// A rollout uses them to start a second container of one service while the first keeps serving.
	Services   []string `json:"services,omitempty"`
	NoDeps     bool     `json:"no_deps,omitempty"`
	NoRecreate bool     `json:"no_recreate,omitempty"`
}

// ComposeDeployer isolates Compose v5 / compose-go execution from the main Agent process.
type ComposeDeployer interface {
	ConfigResolved(ctx context.Context, opts DeployOptions) (*types.ResolvedComposeResult, error)
	Up(ctx context.Context, opts DeployOptions, logSink func(line string)) error
	Down(ctx context.Context, opts DeployOptions, removeVolumes bool) error
	Ps(ctx context.Context, opts DeployOptions) ([]types.ServiceStatus, error)
	Pull(ctx context.Context, opts DeployOptions, logSink func(line string)) error
	Restart(ctx context.Context, opts DeployOptions, logSink func(line string)) error
}

// SubprocessDeployer communicates with the isolated seaport-compose binary via JSON-RPC over stdin/stdout.
// If seaport-compose is not found on PATH during local unit tests, ConfigResolved falls back to a safe pure-Go parser.
type SubprocessDeployer struct {
	RunnerBinary string
}

func NewSubprocessDeployer(binaryPath string) *SubprocessDeployer {
	return &SubprocessDeployer{RunnerBinary: binaryPath}
}

func (d *SubprocessDeployer) resolveBinary() string {
	if d.RunnerBinary != "" {
		return d.RunnerBinary
	}
	if p, err := exec.LookPath("seaport-compose"); err == nil {
		return p
	}
	exe, _ := os.Executable()
	cand := filepath.Join(filepath.Dir(exe), "seaport-compose")
	if _, err := os.Stat(cand); err == nil {
		return cand
	}
	if _, err := os.Stat(cand + ".exe"); err == nil {
		return cand + ".exe"
	}
	return ""
}

func (d *SubprocessDeployer) call(ctx context.Context, method string, opts DeployOptions, removeVolumes bool, logSink func(string), out any) error {
	if err := security.ValidateName("project", opts.ProjectName); err != nil {
		return err
	}
	for _, cf := range opts.ComposeFiles {
		if err := security.ValidateStackFilename(filepath.Base(cf)); err != nil {
			return err
		}
	}
	bin := d.resolveBinary()
	if bin == "" {
		return fmt.Errorf("seaport-compose binary not found")
	}

	// Zero sh -c: invoke binary directly via exec.CommandContext.
	cmd := exec.CommandContext(ctx, bin)
	// The runner hands its environment to docker compose, which resolves ${VAR} in stack files from it.
	cmd.Env = security.ScrubControlPlaneEnv(os.Environ())
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("open runner stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("open runner stdout: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start seaport-compose: %w", err)
	}

	paramsBytes, _ := json.Marshal(map[string]any{
		"options":        opts,
		"remove_volumes": removeVolumes,
	})
	req := rpc.Request{
		JSONRPC: "2.0",
		ID:      "1",
		Method:  method,
		Params:  paramsBytes,
	}
	var writeMu sync.Mutex
	if err := rpc.WriteLine(&writeMu, stdin, req); err != nil {
		_ = stdin.Close()
		_ = cmd.Wait()
		return err
	}
	_ = stdin.Close()

	reader := bufio.NewReaderSize(stdout, 1<<20)
	var rpcErr error
	for {
		line, err := rpc.ReadLine(reader)
		if len(line) > 0 {
			var probe struct {
				ID     string          `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
				Result json.RawMessage `json:"result"`
				Error  *rpc.RPCError   `json:"error"`
			}
			if jerr := json.Unmarshal(line, &probe); jerr == nil {
				if probe.Method == "log" && logSink != nil {
					var lp struct {
						Line string `json:"line"`
					}
					if json.Unmarshal(probe.Params, &lp) == nil {
						logSink(lp.Line)
					}
					continue
				}
				if probe.ID == "1" {
					if probe.Error != nil {
						rpcErr = probe.Error
					} else if out != nil && len(probe.Result) > 0 {
						rpcErr = json.Unmarshal(probe.Result, out)
					}
				}
			}
		}
		if err != nil {
			break
		}
	}

	if waitErr := cmd.Wait(); waitErr != nil && rpcErr == nil {
		return fmt.Errorf("seaport-compose exited with error: %w", waitErr)
	}
	return rpcErr
}

func (d *SubprocessDeployer) ConfigResolved(ctx context.Context, opts DeployOptions) (*types.ResolvedComposeResult, error) {
	if d.resolveBinary() != "" {
		var res types.ResolvedComposeResult
		if err := d.call(ctx, "config_resolved", opts, false, nil, &res); err == nil {
			return &res, nil
		}
	}
	return fallbackResolveCompose(opts)
}

func (d *SubprocessDeployer) Up(ctx context.Context, opts DeployOptions, logSink func(line string)) error {
	return d.call(ctx, "up", opts, false, logSink, nil)
}

func (d *SubprocessDeployer) Down(ctx context.Context, opts DeployOptions, removeVolumes bool) error {
	return d.call(ctx, "down", opts, removeVolumes, nil, nil)
}

func (d *SubprocessDeployer) Ps(ctx context.Context, opts DeployOptions) ([]types.ServiceStatus, error) {
	var out []types.ServiceStatus
	if err := d.call(ctx, "ps", opts, false, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *SubprocessDeployer) Pull(ctx context.Context, opts DeployOptions, logSink func(line string)) error {
	return d.call(ctx, "pull", opts, false, logSink, nil)
}

func (d *SubprocessDeployer) Restart(ctx context.Context, opts DeployOptions, logSink func(line string)) error {
	return d.call(ctx, "restart", opts, false, logSink, nil)
}

var varRefPattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?::-([^}]*))?\}|\$([A-Za-z_][A-Za-z0-9_]*)`)

// fallbackResolveCompose safely parses compose.yaml + .env via SafeStackFS when the subprocess binary is unavailable.
func fallbackResolveCompose(opts DeployOptions) (*types.ResolvedComposeResult, error) {
	sfs, err := security.NewSafeStackFS(opts.StackDir)
	if err != nil {
		return nil, err
	}
	var raw []byte
	if len(opts.ComposeFiles) > 0 {
		raw, err = sfs.ReadFile(filepath.Base(opts.ComposeFiles[0]))
	} else {
		for _, candidate := range []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"} {
			if data, rerr := sfs.ReadFile(candidate); rerr == nil {
				raw = data
				err = nil
				break
			} else {
				err = rerr
			}
		}
	}
	if err != nil {
		return nil, err
	}
	dotEnvMap := map[string]string{}
	if envBytes, err := sfs.ReadFile(".env"); err == nil {
		for _, line := range strings.Split(string(envBytes), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if k, v, ok := strings.Cut(line, "="); ok {
				dotEnvMap[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
			}
		}
	}

	interpolated := varRefPattern.ReplaceAllStringFunc(string(raw), func(m string) string {
		sm := varRefPattern.FindStringSubmatch(m)
		key := sm[1]
		if key == "" {
			key = sm[3]
		}
		if val, ok := dotEnvMap[key]; ok {
			return val
		}
		if sm[2] != "" {
			return sm[2]
		}
		return m
	})

	var doc map[string]any
	if err := yaml.Unmarshal([]byte(interpolated), &doc); err != nil {
		return nil, fmt.Errorf("parse compose yaml: %w", err)
	}
	res := &types.ResolvedComposeResult{
		ResolvedYAML:     interpolated,
		EnvPrecedence:    []types.EnvPrecedenceEntry{},
		PreFlightIssues:  []types.PreFlightIssue{},
		BindMountSources: []string{},
	}
	res.Topology.Nodes = []types.TopologyNode{}
	res.Topology.Edges = []types.TopologyEdge{}
	ExtractTopologyAndPreflight(doc, dotEnvMap, res)
	return res, nil
}

// ExtractTopologyAndPreflight extracts TopologyGraph, EnvPrecedence, BindMountSources, and PreFlightIssues from parsed YAML.
func ExtractTopologyAndPreflight(doc map[string]any, dotEnv map[string]string, res *types.ResolvedComposeResult) {
	services, _ := doc["services"].(map[string]any)
	networks, _ := doc["networks"].(map[string]any)
	volumes, _ := doc["volumes"].(map[string]any)

	for netName, rawNet := range networks {
		internal := false
		if nm, ok := rawNet.(map[string]any); ok {
			if b, ok := nm["internal"].(bool); ok {
				internal = b
			}
		}
		res.Topology.Nodes = append(res.Topology.Nodes, types.TopologyNode{
			ID:       "net:" + netName,
			Kind:     "network",
			Label:    netName,
			Internal: internal,
		})
	}
	for volName := range volumes {
		res.Topology.Nodes = append(res.Topology.Nodes, types.TopologyNode{
			ID:    "vol:" + volName,
			Kind:  "volume",
			Label: volName,
		})
	}

	for svcName, rawSvc := range services {
		svcMap, ok := rawSvc.(map[string]any)
		if !ok {
			continue
		}
		img, _ := svcMap["image"].(string)
		res.Topology.Nodes = append(res.Topology.Nodes, types.TopologyNode{
			ID:    "svc:" + svcName,
			Kind:  "service",
			Label: svcName,
			Meta:  map[string]string{"image": img},
		})

		if cn, ok := svcMap["container_name"].(string); ok && cn != "" {
			res.PreFlightIssues = append(res.PreFlightIssues, types.PreFlightIssue{
				Severity: "warning",
				Service:  svcName,
				Field:    "container_name",
				Message:  fmt.Sprintf("static container_name %q prevents parallel v2 startup during zero-downtime rollout", cn),
			})
		}
		if ports, ok := svcMap["ports"].([]any); ok && len(ports) > 0 {
			for _, p := range ports {
				ps := fmt.Sprint(p)
				if strings.Contains(ps, ":") {
					res.PreFlightIssues = append(res.PreFlightIssues, types.PreFlightIssue{
						Severity: "warning",
						Service:  svcName,
						Field:    "ports",
						Message:  fmt.Sprintf("static host port binding %q may conflict during parallel rollout; prefer reverse proxy internal routing", ps),
					})
				}
			}
		}

		// Collect bind mount sources & volume edges
		if vols, ok := svcMap["volumes"].([]any); ok {
			for idx, v := range vols {
				src := ""
				switch vt := v.(type) {
				case string:
					parts := strings.SplitN(vt, ":", 3)
					if len(parts) >= 2 {
						src = parts[0]
					}
				case map[string]any:
					src, _ = vt["source"].(string)
				}
				if src != "" {
					res.BindMountSources = append(res.BindMountSources, src)
					targetID := "vol:" + src
					if strings.HasPrefix(src, "/") || strings.HasPrefix(src, ".") {
						targetID = fmt.Sprintf("bind:%s:%d", svcName, idx)
						res.Topology.Nodes = append(res.Topology.Nodes, types.TopologyNode{
							ID:    targetID,
							Kind:  "volume",
							Label: src,
							Meta:  map[string]string{"type": "bind"},
						})
					}
					res.Topology.Edges = append(res.Topology.Edges, types.TopologyEdge{
						ID:     fmt.Sprintf("e-vol-%s-%d", svcName, idx),
						Source: "svc:" + svcName,
						Target: targetID,
						Kind:   "volume",
					})
				}
			}
		}

		// Network edges
		switch nets := svcMap["networks"].(type) {
		case []any:
			for idx, n := range nets {
				nName := fmt.Sprint(n)
				res.Topology.Edges = append(res.Topology.Edges, types.TopologyEdge{
					ID:     fmt.Sprintf("e-net-%s-%d", svcName, idx),
					Source: "svc:" + svcName,
					Target: "net:" + nName,
					Kind:   "network",
				})
			}
		case map[string]any:
			idx := 0
			for nName := range nets {
				res.Topology.Edges = append(res.Topology.Edges, types.TopologyEdge{
					ID:     fmt.Sprintf("e-net-%s-%d", svcName, idx),
					Source: "svc:" + svcName,
					Target: "net:" + nName,
					Kind:   "network",
				})
				idx++
			}
		}

		// Environment precedence
		for k, v := range dotEnv {
			res.EnvPrecedence = append(res.EnvPrecedence, types.EnvPrecedenceEntry{
				Service: svcName,
				Key:     k,
				Value:   v,
				Source:  "dot_env",
			})
		}
		switch envs := svcMap["environment"].(type) {
		case map[string]any:
			for k, v := range envs {
				_, existsInDotEnv := dotEnv[k]
				res.EnvPrecedence = append(res.EnvPrecedence, types.EnvPrecedenceEntry{
					Service:    svcName,
					Key:        k,
					Value:      fmt.Sprint(v),
					Source:     "compose_env",
					Overridden: existsInDotEnv,
				})
			}
		case []any:
			for _, item := range envs {
				if k, v, ok := strings.Cut(fmt.Sprint(item), "="); ok {
					_, existsInDotEnv := dotEnv[k]
					res.EnvPrecedence = append(res.EnvPrecedence, types.EnvPrecedenceEntry{
						Service:    svcName,
						Key:        k,
						Value:      v,
						Source:     "compose_env",
						Overridden: existsInDotEnv,
					})
				}
			}
		}
	}
}
