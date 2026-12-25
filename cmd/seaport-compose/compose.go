package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/compose-spec/compose-go/v2/loader"
	composetypes "github.com/compose-spec/compose-go/v2/types"
	"gopkg.in/yaml.v3"
)

var strictNameRegex = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// serviceNameRegex matches Compose service names; it also keeps a name from being read as a command line flag.
var serviceNameRegex = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)

var allowedStackFiles = map[string]struct{}{
	"compose.yaml":        {},
	"compose.yml":         {},
	"docker-compose.yaml": {},
	"docker-compose.yml":  {},
	".env":                {},
}

type DeployOptions struct {
	StackDir       string            `json:"stack_dir"`
	ProjectName    string            `json:"project_name"`
	ComposeFiles   []string          `json:"compose_files"`
	EnvFiles       []string          `json:"env_files"`
	PullPolicy     string            `json:"pull_policy"`
	RemoveOrphans  bool              `json:"remove_orphans"`
	ScaleOverrides map[string]int    `json:"scale_overrides,omitempty"`
	ExtraEnv       map[string]string `json:"extra_env,omitempty"`
	// IsolateEnv runs docker compose with only the allowlisted host variables (pull request previews).
	IsolateEnv bool `json:"isolate_env,omitempty"`
	// ProjectOnly makes `down` address the project by name alone, using container labels instead of stack files.
	ProjectOnly bool `json:"project_only,omitempty"`
	// Services limits `up` to the named services; NoDeps and NoRecreate map to the flags of the same name.
	// A rollout uses them to start a second container of one service while the first keeps serving.
	Services   []string `json:"services,omitempty"`
	NoDeps     bool     `json:"no_deps,omitempty"`
	NoRecreate bool     `json:"no_recreate,omitempty"`
}

// Docker Compose resolves ${VAR} in a stack's files from the environment of the docker compose process, so every
// variable passed to it can be read by whoever writes a compose file. The control plane's own settings (master key,
// JWT secret, database DSN) and the backup repository password must therefore never be inherited.
var composeEnvDeniedPrefixes = []string{"SEAPORT_", "RESTIC_"}

// composeEnvIsolated lists what a pull request preview may inherit: only what the docker CLI needs to find and
// reach the engine.
var composeEnvIsolated = map[string]struct{}{
	"PATH": {}, "HOME": {}, "USER": {}, "LOGNAME": {}, "LANG": {}, "TZ": {}, "TMPDIR": {}, "TMP": {}, "TEMP": {},
	"XDG_CONFIG_HOME": {}, "XDG_RUNTIME_DIR": {}, "SSL_CERT_FILE": {}, "SSL_CERT_DIR": {},
	"DOCKER_HOST": {}, "DOCKER_CONTEXT": {}, "DOCKER_CONFIG": {}, "DOCKER_TLS_VERIFY": {}, "DOCKER_CERT_PATH": {},
	"DOCKER_API_VERSION": {}, "DOCKER_DEFAULT_PLATFORM": {},
	"SYSTEMROOT": {}, "SYSTEMDRIVE": {}, "WINDIR": {}, "COMSPEC": {}, "PATHEXT": {}, "USERPROFILE": {},
	"HOMEDRIVE": {}, "HOMEPATH": {}, "APPDATA": {}, "LOCALAPPDATA": {}, "PROGRAMDATA": {}, "PROGRAMFILES": {},
	"USERNAME": {}, "OS": {}, "PROCESSOR_ARCHITECTURE": {}, "NUMBER_OF_PROCESSORS": {},
}

// composeEnv builds the environment of a docker compose child process from the host environment.
func composeEnv(host []string, extra map[string]string, isolate bool) []string {
	env := make([]string, 0, len(host)+len(extra))
	for _, kv := range host {
		name, _, ok := strings.Cut(kv, "=")
		if !ok || name == "" {
			continue
		}
		upper := strings.ToUpper(name)
		denied := false
		for _, prefix := range composeEnvDeniedPrefixes {
			if strings.HasPrefix(upper, prefix) {
				denied = true
			}
		}
		if _, allowed := composeEnvIsolated[upper]; denied || (isolate && !allowed) {
			continue
		}
		env = append(env, kv)
	}
	for k, v := range extra {
		env = append(env, k+"="+v)
	}
	return env
}

type EnvPrecedenceEntry struct {
	Service    string `json:"service"`
	Key        string `json:"key"`
	Value      string `json:"value"`
	Source     string `json:"source"`
	Overridden bool   `json:"overridden,omitempty"`
}

type TopologyNode struct {
	ID       string            `json:"id"`
	Kind     string            `json:"kind"`
	Label    string            `json:"label"`
	Status   string            `json:"status,omitempty"`
	Internal bool              `json:"internal,omitempty"`
	Meta     map[string]string `json:"meta,omitempty"`
}

type TopologyEdge struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	Target string `json:"target"`
	Kind   string `json:"kind"`
	Label  string `json:"label,omitempty"`
}

type TopologyGraph struct {
	Nodes []TopologyNode `json:"nodes"`
	Edges []TopologyEdge `json:"edges"`
}

type PreFlightIssue struct {
	Severity string `json:"severity"`
	Service  string `json:"service,omitempty"`
	Field    string `json:"field"`
	Message  string `json:"message"`
}

type ResolvedComposeResult struct {
	ResolvedYAML     string               `json:"resolved_yaml"`
	EnvPrecedence    []EnvPrecedenceEntry `json:"env_precedence"`
	Topology         TopologyGraph        `json:"topology"`
	PreFlightIssues  []PreFlightIssue     `json:"pre_flight_issues"`
	BindMountSources []string             `json:"bind_mount_sources"`
}

type ServiceStatus struct {
	Name        string   `json:"name"`
	Service     string   `json:"service"`
	State       string   `json:"state"`
	Health      string   `json:"health,omitempty"`
	Status      string   `json:"status"`
	Image       string   `json:"image"`
	Ports       []string `json:"ports,omitempty"`
	ContainerID string   `json:"container_id"`
}

func validateOptions(opts DeployOptions) (string, []string, error) {
	if !strictNameRegex.MatchString(opts.ProjectName) {
		return "", nil, fmt.Errorf("invalid project_name %q", opts.ProjectName)
	}
	absDir, err := filepath.Abs(opts.StackDir)
	if err != nil {
		return "", nil, fmt.Errorf("resolve stack_dir: %w", err)
	}
	files := opts.ComposeFiles
	if len(files) == 0 {
		for _, cand := range []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"} {
			if _, err := os.Stat(filepath.Join(absDir, cand)); err == nil {
				files = []string{cand}
				break
			}
		}
	}
	if len(files) == 0 {
		return "", nil, fmt.Errorf("no compose file found in %s", absDir)
	}
	for _, f := range files {
		base := filepath.Base(f)
		if _, ok := allowedStackFiles[base]; !ok || base == ".env" {
			return "", nil, fmt.Errorf("disallowed compose filename %q", f)
		}
	}
	return absDir, files, nil
}

func readDotEnv(root *os.Root) map[string]string {
	envMap := map[string]string{}
	f, err := root.Open(".env")
	if err != nil {
		return envMap
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 2<<20))
	if err != nil {
		return envMap
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if k, v, ok := strings.Cut(line, "="); ok {
			envMap[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return envMap
}

// ConfigResolved uses compose-go/v2 loader inside os.OpenRoot to compute interpolated YAML,
// environment variable precedence, topology graph, bind mounts, and static pre-flight warnings.
func ConfigResolved(ctx context.Context, opts DeployOptions) (*ResolvedComposeResult, error) {
	absDir, files, err := validateOptions(opts)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(absDir)
	if err != nil {
		return nil, fmt.Errorf("open stack root: %w", err)
	}
	defer root.Close()

	dotEnv := readDotEnv(root)
	var cfgFiles []composetypes.ConfigFile
	for _, f := range files {
		base := filepath.Base(f)
		fh, err := root.Open(base)
		if err != nil {
			return nil, fmt.Errorf("open %s: %w", base, err)
		}
		content, err := io.ReadAll(io.LimitReader(fh, 8<<20))
		_ = fh.Close()
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", base, err)
		}
		cfgFiles = append(cfgFiles, composetypes.ConfigFile{
			Filename: filepath.Join(absDir, base),
			Content:  content,
		})
	}

	details := composetypes.ConfigDetails{
		WorkingDir:  absDir,
		ConfigFiles: cfgFiles,
		Environment: dotEnv,
	}
	proj, err := loader.LoadWithContext(ctx, details, func(lo *loader.Options) {
		lo.SetProjectName(opts.ProjectName, true)
	})
	if err != nil {
		return nil, fmt.Errorf("compose-go load: %w", err)
	}

	yamlBytes, err := yaml.Marshal(proj)
	if err != nil {
		return nil, fmt.Errorf("marshal resolved compose: %w", err)
	}

	res := &ResolvedComposeResult{
		ResolvedYAML:     string(yamlBytes),
		EnvPrecedence:    []EnvPrecedenceEntry{},
		PreFlightIssues:  []PreFlightIssue{},
		BindMountSources: []string{},
	}
	res.Topology.Nodes = []TopologyNode{}
	res.Topology.Edges = []TopologyEdge{}

	for netName, netCfg := range proj.Networks {
		res.Topology.Nodes = append(res.Topology.Nodes, TopologyNode{
			ID:       "net:" + netName,
			Kind:     "network",
			Label:    netName,
			Internal: netCfg.Internal,
		})
	}
	for volName := range proj.Volumes {
		res.Topology.Nodes = append(res.Topology.Nodes, TopologyNode{
			ID:    "vol:" + volName,
			Kind:  "volume",
			Label: volName,
		})
	}

	for svcName, svc := range proj.Services {
		res.Topology.Nodes = append(res.Topology.Nodes, TopologyNode{
			ID:    "svc:" + svcName,
			Kind:  "service",
			Label: svcName,
			Meta:  map[string]string{"image": svc.Image},
		})
		if svc.ContainerName != "" {
			res.PreFlightIssues = append(res.PreFlightIssues, PreFlightIssue{
				Severity: "warning",
				Service:  svcName,
				Field:    "container_name",
				Message:  fmt.Sprintf("static container_name %q blocks parallel v2 rollout", svc.ContainerName),
			})
		}
		for _, p := range svc.Ports {
			if p.Published != "" {
				res.PreFlightIssues = append(res.PreFlightIssues, PreFlightIssue{
					Severity: "warning",
					Service:  svcName,
					Field:    "ports",
					Message:  fmt.Sprintf("static host port %s:%d may collide during rolling update", p.Published, p.Target),
				})
			}
		}
		for idx, vol := range svc.Volumes {
			if vol.Source == "" {
				continue
			}
			res.BindMountSources = append(res.BindMountSources, vol.Source)
			targetID := "vol:" + vol.Source
			if vol.Type == composetypes.VolumeTypeBind {
				targetID = fmt.Sprintf("bind:%s:%d", svcName, idx)
				res.Topology.Nodes = append(res.Topology.Nodes, TopologyNode{
					ID:    targetID,
					Kind:  "volume",
					Label: vol.Source,
					Meta:  map[string]string{"type": "bind"},
				})
			}
			res.Topology.Edges = append(res.Topology.Edges, TopologyEdge{
				ID:     fmt.Sprintf("e-vol-%s-%d", svcName, idx),
				Source: "svc:" + svcName,
				Target: targetID,
				Kind:   "volume",
			})
		}
		idx := 0
		for netName := range svc.Networks {
			res.Topology.Edges = append(res.Topology.Edges, TopologyEdge{
				ID:     fmt.Sprintf("e-net-%s-%d", svcName, idx),
				Source: "svc:" + svcName,
				Target: "net:" + netName,
				Kind:   "network",
			})
			idx++
		}
		for dep := range svc.DependsOn {
			res.Topology.Edges = append(res.Topology.Edges, TopologyEdge{
				ID:     fmt.Sprintf("e-dep-%s-%s", svcName, dep),
				Source: "svc:" + svcName,
				Target: "svc:" + dep,
				Kind:   "depends_on",
			})
		}
		for k, v := range dotEnv {
			res.EnvPrecedence = append(res.EnvPrecedence, EnvPrecedenceEntry{
				Service: svcName,
				Key:     k,
				Value:   v,
				Source:  "dot_env",
			})
		}
		for k, v := range svc.Environment {
			val := ""
			if v != nil {
				val = *v
			}
			_, overridden := dotEnv[k]
			res.EnvPrecedence = append(res.EnvPrecedence, EnvPrecedenceEntry{
				Service:    svcName,
				Key:        k,
				Value:      val,
				Source:     "compose_env",
				Overridden: overridden,
			})
		}
	}

	return res, nil
}

func buildBaseArgs(absDir string, files []string, projectName string) []string {
	args := []string{"compose", "--project-directory", absDir, "-p", projectName}
	for _, f := range files {
		args = append(args, "-f", filepath.Join(absDir, filepath.Base(f)))
	}
	return args
}

// ComposeUp runs `docker compose up -d` via exec.CommandContext (zero sh -c).
func ComposeUp(ctx context.Context, opts DeployOptions, logSink func(string)) error {
	absDir, files, err := validateOptions(opts)
	if err != nil {
		return err
	}
	args := append(buildBaseArgs(absDir, files, opts.ProjectName), "up", "-d")
	if opts.RemoveOrphans {
		args = append(args, "--remove-orphans")
	}
	if opts.PullPolicy != "" {
		switch opts.PullPolicy {
		case "always", "missing", "never":
			args = append(args, "--pull", opts.PullPolicy)
		default:
			return fmt.Errorf("invalid pull policy %q", opts.PullPolicy)
		}
	}
	if opts.NoDeps {
		args = append(args, "--no-deps")
	}
	if opts.NoRecreate {
		args = append(args, "--no-recreate")
	}
	for svc, scale := range opts.ScaleOverrides {
		if !serviceNameRegex.MatchString(svc) || scale < 0 {
			return fmt.Errorf("invalid scale override %q=%d", svc, scale)
		}
		args = append(args, "--scale", svc+"="+strconv.Itoa(scale))
	}
	for _, svc := range opts.Services {
		if !serviceNameRegex.MatchString(svc) {
			return fmt.Errorf("invalid service name %q", svc)
		}
		args = append(args, svc)
	}
	return runDockerCompose(ctx, absDir, args, composeEnv(os.Environ(), opts.ExtraEnv, opts.IsolateEnv), logSink)
}

// ComposeDown runs `docker compose down` via exec.CommandContext (zero sh -c).
//
// With ProjectOnly the project is addressed by name alone: Docker Compose then finds its containers, networks and
// volumes through their project label. That works when the stack files are missing or broken, and it can only
// ever remove what this project created.
func ComposeDown(ctx context.Context, opts DeployOptions, removeVolumes bool) error {
	var args []string
	var workDir string
	if opts.ProjectOnly {
		if !strictNameRegex.MatchString(opts.ProjectName) {
			return fmt.Errorf("invalid project_name %q", opts.ProjectName)
		}
		// An empty directory guarantees that no compose file is picked up by discovery.
		emptyDir, err := os.MkdirTemp("", "seaport-down-*")
		if err != nil {
			return fmt.Errorf("create working directory: %w", err)
		}
		defer os.RemoveAll(emptyDir)
		workDir = emptyDir
		args = []string{"compose", "-p", opts.ProjectName, "down"}
	} else {
		absDir, files, err := validateOptions(opts)
		if err != nil {
			return err
		}
		workDir = absDir
		args = append(buildBaseArgs(absDir, files, opts.ProjectName), "down")
	}
	if opts.RemoveOrphans {
		args = append(args, "--remove-orphans")
	}
	if removeVolumes {
		args = append(args, "-v")
	}
	return runDockerCompose(ctx, workDir, args, composeEnv(os.Environ(), opts.ExtraEnv, opts.IsolateEnv), nil)
}

// ComposePull runs `docker compose pull` via exec.CommandContext (zero sh -c).
func ComposePull(ctx context.Context, opts DeployOptions, logSink func(string)) error {
	absDir, files, err := validateOptions(opts)
	if err != nil {
		return err
	}
	args := append(buildBaseArgs(absDir, files, opts.ProjectName), "pull")
	return runDockerCompose(ctx, absDir, args, composeEnv(os.Environ(), opts.ExtraEnv, opts.IsolateEnv), logSink)
}

// ComposeRestart runs `docker compose restart` via exec.CommandContext (zero sh -c).
func ComposeRestart(ctx context.Context, opts DeployOptions, logSink func(string)) error {
	absDir, files, err := validateOptions(opts)
	if err != nil {
		return err
	}
	args := append(buildBaseArgs(absDir, files, opts.ProjectName), "restart")
	return runDockerCompose(ctx, absDir, args, composeEnv(os.Environ(), opts.ExtraEnv, opts.IsolateEnv), logSink)
}

// ComposePs runs `docker compose ps --format json` via exec.CommandContext.
func ComposePs(ctx context.Context, opts DeployOptions) ([]ServiceStatus, error) {
	absDir, files, err := validateOptions(opts)
	if err != nil {
		return nil, err
	}
	args := append(buildBaseArgs(absDir, files, opts.ProjectName), "ps", "--all", "--format", "json")
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Dir = absDir
	cmd.Env = composeEnv(os.Environ(), opts.ExtraEnv, opts.IsolateEnv)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("docker compose ps: %w", err)
	}
	statuses := []ServiceStatus{}
	type psItem struct {
		ID      string `json:"ID"`
		Name    string `json:"Name"`
		Service string `json:"Service"`
		State   string `json:"State"`
		Health  string `json:"Health"`
		Status  string `json:"Status"`
		Image   string `json:"Image"`
	}
	trimmed := strings.TrimSpace(string(out))
	if strings.HasPrefix(trimmed, "[") {
		var items []psItem
		if json.Unmarshal([]byte(trimmed), &items) == nil {
			for _, item := range items {
				statuses = append(statuses, ServiceStatus{
					ContainerID: item.ID,
					Name:        item.Name,
					Service:     item.Service,
					State:       item.State,
					Health:      item.Health,
					Status:      item.Status,
					Image:       item.Image,
				})
			}
			return statuses, nil
		}
	}
	for _, line := range strings.Split(trimmed, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var item psItem
		if json.Unmarshal([]byte(line), &item) == nil {
			statuses = append(statuses, ServiceStatus{
				ContainerID: item.ID,
				Name:        item.Name,
				Service:     item.Service,
				State:       item.State,
				Health:      item.Health,
				Status:      item.Status,
				Image:       item.Image,
			})
		}
	}
	return statuses, nil
}

func runDockerCompose(ctx context.Context, workDir string, args []string, env []string, logSink func(string)) error {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Dir = workDir
	cmd.Env = env
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start docker compose: %w", err)
	}
	var wg sync.WaitGroup
	var tailMu sync.Mutex
	var tail []string
	streamReader := func(r io.Reader) {
		defer wg.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			if logSink != nil {
				logSink(sc.Text())
				continue
			}
			// Without a log sink (down) the last lines are the only explanation of a failure.
			tailMu.Lock()
			if tail = append(tail, sc.Text()); len(tail) > 15 {
				tail = tail[1:]
			}
			tailMu.Unlock()
		}
	}
	wg.Add(2)
	go streamReader(stdout)
	go streamReader(stderr)
	wg.Wait()
	if err := cmd.Wait(); err != nil {
		if len(tail) > 0 {
			return fmt.Errorf("docker compose failed: %w: %s", err, strings.Join(tail, " | "))
		}
		return fmt.Errorf("docker compose failed: %w", err)
	}
	return nil
}
