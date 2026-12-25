package rollout

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/kingpac-dev/compose-seaport/internal/agent/composeclient"
	"github.com/kingpac-dev/compose-seaport/internal/agent/proxy"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
)

// ContainerInfo is what a rollout needs to know about a container of the stack.
type ContainerInfo struct {
	ID      string
	Name    string
	Service string
	Running bool
	// Health is the Docker healthcheck status ("healthy", "starting", "unhealthy"), or "" without a healthcheck.
	Health string
	// IPs maps network name to the container's address on it.
	IPs map[string]string
}

// Containers lists and removes the containers of a Compose project.
type Containers interface {
	ProjectContainers(ctx context.Context, project string) ([]ContainerInfo, error)
	// StopAndRemove lets the container finish its open requests before it is removed.
	StopAndRemove(ctx context.Context, id string) error
	// ForceRemove removes a container that never received traffic, without waiting.
	ForceRemove(ctx context.Context, id string) error
	// TailLogs returns the last output lines of a container.
	TailLogs(ctx context.Context, id string, lines int) []string
}

// Composer is the part of the Compose runner a rollout uses.
type Composer interface {
	ConfigResolved(ctx context.Context, opts composeclient.DeployOptions) (*types.ResolvedComposeResult, error)
	Up(ctx context.Context, opts composeclient.DeployOptions, logSink func(line string)) error
	Pull(ctx context.Context, opts composeclient.DeployOptions, logSink func(line string)) error
}

// RunRequest describes one rollout of a stack behind its reverse proxy route.
type RunRequest struct {
	Options composeclient.DeployOptions `json:"options"`
	// Route is the stack's own proxy route; its upstream decides which service is rolled out.
	Route proxy.RouteSpec `json:"route"`
	// NodeRoutes are all routes of this node as the control plane knows them. They are applied first, because the
	// proxy driver always publishes its complete route table and may have lost it in a restart.
	NodeRoutes     []proxy.RouteSpec `json:"node_routes"`
	StartPeriodSec int               `json:"start_period_sec"`
	DrainSec       int               `json:"drain_sec"`
}

// RunResult reports what a rollout did. Mode is "zero_downtime" when traffic was moved to a new container, or
// "started" when the stack was not running and was simply started.
type RunResult struct {
	OK           bool     `json:"ok"`
	Error        string   `json:"error,omitempty"`
	Mode         string   `json:"mode,omitempty"`
	Service      string   `json:"service,omitempty"`
	NewUpstreams []string `json:"new_upstreams,omitempty"`
	Logs         []string `json:"logs"`
}

// Live performs rollouts against a real Docker Engine and reverse proxy.
type Live struct {
	Compose    Composer
	Containers Containers
	Proxy      proxy.ProxyDriver
	// Probe reports whether addr accepts connections (and answers healthPath, when set). Nil uses probeUpstream.
	Probe func(ctx context.Context, addr, healthPath string) bool
}

// Run replaces the container behind the stack's proxy route without interrupting traffic:
//
//  1. find the service the route points at and refuse settings that forbid a second container
//  2. pull images and start a second container of that service next to the running one
//  3. wait until the new container is healthy; remove it again if it never gets there
//  4. switch the proxy route to the new container, let open requests finish, remove the old container
//  5. bring the rest of the stack in line with the compose file
//
// Nothing is changed when step 1 fails, and the old container keeps all traffic until step 4.
func (l *Live) Run(ctx context.Context, req RunRequest) RunResult {
	res := RunResult{Logs: []string{}}
	logf := func(format string, args ...any) {
		res.Logs = append(res.Logs, fmt.Sprintf(format, args...))
	}
	sink := func(line string) { res.Logs = append(res.Logs, line) }
	fail := func(format string, args ...any) RunResult {
		res.OK = false
		res.Error = fmt.Sprintf(format, args...)
		logf("rollout stopped: %s", res.Error)
		return res
	}
	project := req.Options.ProjectName

	containers, err := l.Containers.ProjectContainers(ctx, project)
	if err != nil {
		return fail("list containers of stack %s: %v", project, err)
	}
	var running []ContainerInfo
	for _, c := range containers {
		if c.Running {
			running = append(running, c)
		}
	}
	if len(running) == 0 {
		logf("stack %s has no running containers: starting it normally", project)
		if err := l.Compose.Pull(ctx, req.Options, sink); err != nil {
			return fail("pull images: %v", err)
		}
		if err := l.Compose.Up(ctx, req.Options, sink); err != nil {
			return fail("start stack: %v", err)
		}
		res.OK, res.Mode = true, "started"
		return res
	}

	old, network, port, err := findRoutedContainer(running, req.Route.UpstreamAddrs)
	if err != nil {
		return fail("%v", err)
	}
	res.Service = old.Service
	logf("proxy route %s points at service %s (container %s, port %s)", req.Route.RouteID, old.Service, old.Name, port)

	resolved, err := l.Compose.ConfigResolved(ctx, req.Options)
	if err != nil {
		return fail("read compose file: %v", err)
	}
	for _, issue := range resolved.PreFlightIssues {
		if issue.Service == old.Service && (issue.Field == "container_name" || issue.Field == "ports") {
			return fail("service %s cannot run a second container beside the current one: %s. Remove that setting (the proxy route does not need a fixed name or host port), or use Pull and Up, which restarts the service with a short interruption", old.Service, issue.Message)
		}
	}

	// From here on things change, in an order that keeps the old container serving until the new one is proven.
	nodeRoutes, hasOwn := append([]proxy.RouteSpec{}, req.NodeRoutes...), false
	for _, route := range nodeRoutes {
		hasOwn = hasOwn || route.RouteID == req.Route.RouteID
	}
	if !hasOwn {
		nodeRoutes = append(nodeRoutes, req.Route)
	}
	for _, route := range nodeRoutes {
		if err := l.Proxy.ApplyRoute(ctx, route); err != nil {
			return fail("reverse proxy is not accepting routes (%s): %v", route.RouteID, err)
		}
	}
	logf("pulling images")
	if err := l.Compose.Pull(ctx, req.Options, sink); err != nil {
		return fail("pull images: %v", err)
	}

	backend := &liveBackend{live: l, req: req, old: old, network: network, port: port, sink: sink}
	spec := RolloutSpec{
		StackID:          project,
		RouteID:          req.Route.RouteID,
		Domains:          req.Route.Domains,
		OldContainerID:   old.ID,
		StartPeriod:      time.Duration(req.StartPeriodSec) * time.Second,
		HealthPollEvery:  time.Second,
		DrainGracePeriod: time.Duration(req.DrainSec) * time.Second,
		EnableTLS:        req.Route.EnableTLS,
	}
	if spec.StartPeriod <= 0 {
		spec.StartPeriod = 2 * time.Minute
	}
	err = NewController(l.Proxy, backend).Execute(ctx, spec, func(ev types.RolloutEvent) {
		logf("[%s %s] %s", ev.Step, ev.Status, ev.Message)
	})
	if err != nil {
		// A new container that was started but never took traffic must not stay behind, and the proxy must keep
		// (or get back) the old container's address even if the switch failed half way.
		backend.removeStrayReplicas(context.Background())
		if rerr := l.Proxy.ApplyRoute(context.Background(), req.Route); rerr != nil {
			logf("warning: could not re-apply the previous proxy route: %v", rerr)
		}
		return fail("%v", err)
	}
	res.NewUpstreams = []string{backend.newAddr}
	res.Mode = "zero_downtime"

	// The routed service already matches the compose file, so this only touches the other services.
	logf("bringing the remaining services in line with the compose file")
	if err := l.Compose.Up(ctx, req.Options, sink); err != nil {
		return fail("traffic is on the new container of %s, but updating the remaining services failed: %v", old.Service, err)
	}
	res.OK = true
	return res
}

// findRoutedContainer finds the running container a proxy upstream points at, by address, container name or
// service name. All upstreams must lead to the same single container.
func findRoutedContainer(running []ContainerInfo, upstreams []string) (c ContainerInfo, network, port string, err error) {
	if len(upstreams) == 0 {
		return c, "", "", fmt.Errorf("the proxy route has no upstream address")
	}
	found := false
	for _, upstream := range upstreams {
		host, p, splitErr := net.SplitHostPort(strings.TrimSpace(upstream))
		if splitErr != nil {
			return c, "", "", fmt.Errorf("proxy upstream %q is not host:port", upstream)
		}
		for _, candidate := range running {
			matchedNetwork := ""
			for netName, ip := range candidate.IPs {
				if ip == host {
					matchedNetwork = netName
				}
			}
			if matchedNetwork == "" && (candidate.Name == host || candidate.Service == host) && len(candidate.IPs) == 1 {
				for netName := range candidate.IPs {
					matchedNetwork = netName
				}
			}
			if matchedNetwork == "" {
				continue
			}
			if found && candidate.ID != c.ID {
				return c, "", "", fmt.Errorf("the proxy route points at more than one container (%s and %s); a rollout replaces one container at a time", c.Name, candidate.Name)
			}
			c, network, port, found = candidate, matchedNetwork, p, true
		}
	}
	if !found {
		return c, "", "", fmt.Errorf("the proxy route (%s) does not point at a running container of this stack, so there is nothing to switch traffic to. Point the route at the service's container address, or use Pull and Up", strings.Join(upstreams, ", "))
	}
	siblings := 0
	for _, candidate := range running {
		if candidate.Service == c.Service {
			siblings++
		}
	}
	if siblings != 1 {
		return c, "", "", fmt.Errorf("service %s runs %d containers; a rollout handles services with one container", c.Service, siblings)
	}
	return c, network, port, nil
}

type liveBackend struct {
	live    *Live
	req     RunRequest
	old     ContainerInfo
	network string
	port    string
	sink    func(string)
	newID   string
	newAddr string
}

// StartV2Replica starts a second container of the routed service. --no-recreate leaves the running container
// untouched even though the compose file or image changed; the new container is created from the current file.
func (b *liveBackend) StartV2Replica(ctx context.Context, _ string) (string, string, error) {
	opts := b.req.Options
	opts.Services = []string{b.old.Service}
	opts.NoDeps, opts.NoRecreate, opts.RemoveOrphans = true, true, false
	opts.ScaleOverrides = map[string]int{b.old.Service: 2}
	if err := b.live.Compose.Up(ctx, opts, b.sink); err != nil {
		return "", "", err
	}
	replicas, err := b.replicas(ctx)
	if err != nil {
		return "", "", err
	}
	if len(replicas) != 1 {
		return "", "", fmt.Errorf("expected one new container of service %s, found %d", b.old.Service, len(replicas))
	}
	if !replicas[0].Running {
		return "", "", fmt.Errorf("new container %s stopped right after it started; its last output is in this log", replicas[0].Name)
	}
	ip := replicas[0].IPs[b.network]
	if ip == "" {
		return "", "", fmt.Errorf("new container %s has no address on network %s", replicas[0].Name, b.network)
	}
	b.newID, b.newAddr = replicas[0].ID, net.JoinHostPort(ip, b.port)
	return b.newID, b.newAddr, nil
}

// replicas returns the containers of the routed service other than the old one.
func (b *liveBackend) replicas(ctx context.Context) ([]ContainerInfo, error) {
	all, err := b.live.Containers.ProjectContainers(ctx, b.req.Options.ProjectName)
	if err != nil {
		return nil, err
	}
	var out []ContainerInfo
	for _, c := range all {
		if c.Service == b.old.Service && c.ID != b.old.ID {
			out = append(out, c)
		}
	}
	return out, nil
}

func (b *liveBackend) CheckHealth(ctx context.Context, v2ID, v2Addr string) (bool, error) {
	replicas, err := b.replicas(ctx)
	if err != nil {
		return false, err
	}
	for _, c := range replicas {
		if c.ID != v2ID {
			continue
		}
		if !c.Running || (c.Health != "" && c.Health != "healthy") {
			return false, nil
		}
		probe := b.live.Probe
		if probe == nil {
			probe = probeUpstream
		}
		return probe(ctx, v2Addr, b.req.Route.HealthCheckPath), nil
	}
	return false, fmt.Errorf("new container %s disappeared", v2ID)
}

func (b *liveBackend) StopAndRemove(ctx context.Context, id string) error {
	if id == b.newID {
		return b.discard(ctx, ContainerInfo{ID: id, Name: "new container"})
	}
	return b.live.Containers.StopAndRemove(ctx, id)
}

// discard removes a new container that never received traffic. Its last output usually explains the failure,
// so it is copied into the rollout log first.
func (b *liveBackend) discard(ctx context.Context, c ContainerInfo) error {
	for _, line := range b.live.Containers.TailLogs(ctx, c.ID, 20) {
		b.sink(fmt.Sprintf("[%s] %s", c.Name, line))
	}
	return b.live.Containers.ForceRemove(ctx, c.ID)
}

// removeStrayReplicas removes new containers left over from a rollout that failed before the traffic switch.
func (b *liveBackend) removeStrayReplicas(ctx context.Context) {
	replicas, err := b.replicas(ctx)
	if err != nil {
		return
	}
	for _, c := range replicas {
		_ = b.discard(ctx, c)
	}
}

// probeUpstream checks that addr accepts TCP connections and, when healthPath is set, answers it without a
// server error. It runs where the reverse proxy runs, so it sees what the proxy will see.
func probeUpstream(ctx context.Context, addr, healthPath string) bool {
	dialer := net.Dialer{Timeout: 2 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return false
	}
	_ = conn.Close()
	if strings.TrimSpace(healthPath) == "" {
		return true
	}
	if !strings.HasPrefix(healthPath, "/") {
		healthPath = "/" + healthPath
	}
	reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, "http://"+addr+healthPath, nil)
	if err != nil {
		return false
	}
	resp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode < 500
}

// DockerCLI implements Containers with the docker command line client (no shell involved).
type DockerCLI struct{}

func dockerOutput(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "docker", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("docker %s: %s", args[0], strings.TrimSpace(firstLine(stderr.String(), err.Error())))
	}
	return stdout.String(), nil
}

func firstLine(s, fallback string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return fallback
	}
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func (DockerCLI) ProjectContainers(ctx context.Context, project string) ([]ContainerInfo, error) {
	ids, err := dockerOutput(ctx, "ps", "-a", "-q", "--no-trunc", "--filter", "label=com.docker.compose.project="+project)
	if err != nil {
		return nil, err
	}
	idList := strings.Fields(ids)
	if len(idList) == 0 {
		return nil, nil
	}
	raw, err := dockerOutput(ctx, append([]string{"inspect"}, idList...)...)
	if err != nil {
		return nil, err
	}
	return parseInspect([]byte(raw))
}

// parseInspect reads `docker inspect` output for containers.
func parseInspect(raw []byte) ([]ContainerInfo, error) {
	var items []struct {
		ID     string `json:"Id"`
		Name   string `json:"Name"`
		Config struct {
			Labels map[string]string `json:"Labels"`
		} `json:"Config"`
		State struct {
			Running bool `json:"Running"`
			Health  *struct {
				Status string `json:"Status"`
			} `json:"Health"`
		} `json:"State"`
		NetworkSettings struct {
			Networks map[string]struct {
				IPAddress string `json:"IPAddress"`
			} `json:"Networks"`
		} `json:"NetworkSettings"`
	}
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("read docker inspect output: %w", err)
	}
	out := make([]ContainerInfo, 0, len(items))
	for _, it := range items {
		info := ContainerInfo{
			ID:      it.ID,
			Name:    strings.TrimPrefix(it.Name, "/"),
			Service: it.Config.Labels["com.docker.compose.service"],
			Running: it.State.Running,
			IPs:     map[string]string{},
		}
		if it.State.Health != nil {
			info.Health = it.State.Health.Status
		}
		for name, n := range it.NetworkSettings.Networks {
			if n.IPAddress != "" {
				info.IPs[name] = n.IPAddress
			}
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// TailLogs returns the last output lines of a container.
func (DockerCLI) TailLogs(ctx context.Context, id string, lines int) []string {
	cmd := exec.CommandContext(ctx, "docker", "logs", "--tail", fmt.Sprint(lines), id)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil
	}
	var result []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			result = append(result, line)
		}
	}
	return result
}

// ForceRemove removes a container immediately.
func (DockerCLI) ForceRemove(ctx context.Context, id string) error {
	if _, err := dockerOutput(ctx, "rm", "--force", id); err != nil && !strings.Contains(err.Error(), "No such container") {
		return err
	}
	return nil
}

// StopAndRemove stops a container gracefully (so it can finish open requests) and removes it.
func (DockerCLI) StopAndRemove(ctx context.Context, id string) error {
	if _, err := dockerOutput(ctx, "stop", "-t", "30", id); err != nil && !strings.Contains(err.Error(), "No such container") {
		return err
	}
	if _, err := dockerOutput(ctx, "rm", "--force", id); err != nil && !strings.Contains(err.Error(), "No such container") {
		return err
	}
	return nil
}
