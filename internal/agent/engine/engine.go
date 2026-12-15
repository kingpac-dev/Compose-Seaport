package engine

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/kingpac-dev/compose-seaport/internal/agent/hostops"
	"github.com/kingpac-dev/compose-seaport/pkg/types"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// EngineAPI abstracts Docker Engine v29 operations for real Moby clients and test mocks.
type EngineAPI interface {
	Ping(ctx context.Context) (string, error)
	ListContainers(ctx context.Context, all bool) ([]types.ContainerSummary, error)
	InspectContainer(ctx context.Context, id string) (container.InspectResponse, error)
	StartContainer(ctx context.Context, id string) error
	StopContainer(ctx context.Context, id string) error
	RestartContainer(ctx context.Context, id string) error
	RemoveContainer(ctx context.Context, id string, force bool) error
	ContainerLogs(ctx context.Context, id string, follow bool, tail string) (io.ReadCloser, bool, error)
	ContainerStatsOnce(ctx context.Context, id string) (map[string]any, error)
	ExecAttach(ctx context.Context, containerID string, cmd []string, cols, rows uint) (execID string, hijacked io.ReadWriteCloser, err error)
	ExecResize(ctx context.Context, execID string, cols, rows uint) error

	ListImages(ctx context.Context) ([]types.ImageSummary, error)
	PullImage(ctx context.Context, ref string) error
	RemoveImage(ctx context.Context, id string, force bool) error

	ListVolumes(ctx context.Context) ([]types.VolumeSummary, error)
	CreateVolume(ctx context.Context, name, driver string) (types.VolumeSummary, error)
	RemoveVolume(ctx context.Context, name string, force bool) error
	BrowseContainerArchive(ctx context.Context, containerID, targetPath string) ([]types.ArchiveEntry, []byte, error)
	WriteContainerArchiveFile(ctx context.Context, containerID, destDir, filename string, data []byte) error

	ListNetworks(ctx context.Context) ([]types.NetworkSummary, error)
	CreateNetwork(ctx context.Context, name, driver string, internal bool) (string, error)
	RemoveNetwork(ctx context.Context, id string) error
	ConnectNetwork(ctx context.Context, networkID, containerID string) error
	DisconnectNetwork(ctx context.Context, networkID, containerID string) error

	DiscoverCLIStacks(ctx context.Context) ([]types.Stack, error)
	Close() error
}

// MobyEngine wraps github.com/moby/moby/client with Automatic API Version Negotiation.
type MobyEngine struct {
	cli *client.Client
}

// NewMobyEngine initializes a Docker Engine v29 client using FromEnv and automatic API negotiation.
func NewMobyEngine() (*MobyEngine, error) {
	cli, err := client.New(client.FromEnv, client.WithAPIVersionNegotiation())
	if err != nil {
		return nil, fmt.Errorf("create moby client: %w", err)
	}
	return &MobyEngine{cli: cli}, nil
}

// NewMobyEngineWithConfig initializes a Docker Engine client targeting a specific socket or TCP/TLS endpoint URL.
func NewMobyEngineWithConfig(hostURL string, tlsCfg *tls.Config) (*MobyEngine, error) {
	hostURL = strings.TrimSpace(hostURL)
	if hostURL != "" && !strings.Contains(hostURL, "://") {
		hostURL = "tcp://" + hostURL
	}
	opts := []client.Opt{
		client.WithAPIVersionNegotiation(),
		client.WithTimeout(10 * time.Second),
	}
	if hostURL != "" {
		opts = append(opts, client.WithHost(hostURL))
	} else {
		opts = append(opts, client.WithHostFromEnv())
	}
	if tlsCfg != nil {
		hc := &http.Client{
			Timeout:   15 * time.Second,
			Transport: &http.Transport{TLSClientConfig: tlsCfg},
		}
		opts = append(opts, client.WithHTTPClient(hc), client.WithScheme("https"))
	}
	cli, err := client.New(opts...)
	if err != nil {
		return nil, fmt.Errorf("create moby client for %q: %w", hostURL, err)
	}
	return &MobyEngine{cli: cli}, nil
}

func (m *MobyEngine) Close() error {
	if m.cli != nil {
		return m.cli.Close()
	}
	return nil
}

func (m *MobyEngine) Ping(ctx context.Context) (string, error) {
	res, err := m.cli.Ping(ctx, client.PingOptions{})
	if err != nil {
		return "", err
	}
	return res.APIVersion, nil
}

// SwarmActive reports whether this Docker Engine is currently part of an active Swarm cluster.
func (m *MobyEngine) SwarmActive(ctx context.Context) bool {
	if m == nil || m.cli == nil {
		return false
	}
	info, err := m.cli.Info(ctx, client.InfoOptions{})
	if err != nil {
		return false
	}
	return info.Info.Swarm.LocalNodeState == "active" || info.Info.Swarm.ControlAvailable
}

func (m *MobyEngine) ListContainers(ctx context.Context, all bool) ([]types.ContainerSummary, error) {
	res, err := m.cli.ContainerList(ctx, client.ContainerListOptions{All: all})
	if err != nil {
		return nil, fmt.Errorf("container list: %w", err)
	}
	out := make([]types.ContainerSummary, 0, len(res.Items))
	for _, c := range res.Items {
		ports := make([]types.PortBinding, 0, len(c.Ports))
		for _, p := range c.Ports {
			ip := ""
			if p.IP.IsValid() {
				ip = p.IP.String()
			}
			ports = append(ports, types.PortBinding{
				IP:          ip,
				PrivatePort: p.PrivatePort,
				PublicPort:  p.PublicPort,
				Type:        p.Type,
			})
		}
		out = append(out, types.ContainerSummary{
			ID:         c.ID,
			Names:      c.Names,
			Image:      c.Image,
			State:      string(c.State),
			Status:     c.Status,
			Created:    c.Created,
			Labels:     c.Labels,
			Ports:      ports,
			StackName:  c.Labels["com.docker.compose.project"],
			WorkingDir: c.Labels["com.docker.compose.project.working_dir"],
		})
	}
	return out, nil
}

func (m *MobyEngine) InspectContainer(ctx context.Context, id string) (container.InspectResponse, error) {
	res, err := m.cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return container.InspectResponse{}, err
	}
	return res.Container, nil
}

func (m *MobyEngine) StartContainer(ctx context.Context, id string) error {
	_, err := m.cli.ContainerStart(ctx, id, client.ContainerStartOptions{})
	return err
}

func (m *MobyEngine) StopContainer(ctx context.Context, id string) error {
	t := 15
	_, err := m.cli.ContainerStop(ctx, id, client.ContainerStopOptions{Timeout: &t})
	return err
}

func (m *MobyEngine) RestartContainer(ctx context.Context, id string) error {
	t := 15
	_, err := m.cli.ContainerRestart(ctx, id, client.ContainerRestartOptions{Timeout: &t})
	return err
}

func (m *MobyEngine) RemoveContainer(ctx context.Context, id string, force bool) error {
	_, err := m.cli.ContainerRemove(ctx, id, client.ContainerRemoveOptions{Force: force})
	return err
}

func (m *MobyEngine) ContainerLogs(ctx context.Context, id string, follow bool, tail string) (io.ReadCloser, bool, error) {
	insp, err := m.InspectContainer(ctx, id)
	hasTTY := false
	if err == nil && insp.Config != nil {
		hasTTY = insp.Config.Tty
	}
	if tail == "" {
		tail = "200"
	}
	rc, err := m.cli.ContainerLogs(ctx, id, client.ContainerLogsOptions{
		ShowStdout: true,
		ShowStderr: true,
		Follow:     follow,
		Tail:       tail,
		Timestamps: true,
	})
	return rc, hasTTY, err
}

func (m *MobyEngine) ContainerStatsOnce(ctx context.Context, id string) (map[string]any, error) {
	res, err := m.cli.ContainerStats(ctx, id, client.ContainerStatsOptions{Stream: false})
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var stats map[string]any
	if err := json.NewDecoder(res.Body).Decode(&stats); err != nil {
		return nil, err
	}
	return stats, nil
}

func (m *MobyEngine) ExecAttach(ctx context.Context, containerID string, cmd []string, cols, rows uint) (string, io.ReadWriteCloser, error) {
	if len(cmd) == 0 {
		cmd = []string{"/bin/sh"}
	}
	created, err := m.cli.ExecCreate(ctx, containerID, client.ExecCreateOptions{
		TTY:          true,
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
		Cmd:          cmd,
		ConsoleSize:  client.ConsoleSize{Height: rows, Width: cols},
	})
	if err != nil {
		return "", nil, err
	}
	attached, err := m.cli.ExecAttach(ctx, created.ID, client.ExecAttachOptions{
		TTY:         true,
		ConsoleSize: client.ConsoleSize{Height: rows, Width: cols},
	})
	if err != nil {
		return "", nil, err
	}
	return created.ID, &hijackWrapper{h: attached.HijackedResponse}, nil
}

type hijackWrapper struct {
	h client.HijackedResponse
}

func (w *hijackWrapper) Read(p []byte) (int, error)  { return w.h.Reader.Read(p) }
func (w *hijackWrapper) Write(p []byte) (int, error) { return w.h.Conn.Write(p) }
func (w *hijackWrapper) Close() error                { w.h.Close(); return nil }

func (m *MobyEngine) ExecResize(ctx context.Context, execID string, cols, rows uint) error {
	_, err := m.cli.ExecResize(ctx, execID, client.ExecResizeOptions{
		Height: rows,
		Width:  cols,
	})
	return err
}

func (m *MobyEngine) ListImages(ctx context.Context) ([]types.ImageSummary, error) {
	res, err := m.cli.ImageList(ctx, client.ImageListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]types.ImageSummary, 0, len(res.Items))
	for _, img := range res.Items {
		out = append(out, types.ImageSummary{
			ID:       img.ID,
			RepoTags: img.RepoTags,
			Size:     img.Size,
			Created:  img.Created,
		})
	}
	return out, nil
}

func (m *MobyEngine) PullImage(ctx context.Context, ref string) error {
	return m.PullImageWithAuth(ctx, ref, "")
}

// PullImageWithAuth pulls an OCI image with optional base64 JSON X-Registry-Auth credentials.
func (m *MobyEngine) PullImageWithAuth(ctx context.Context, ref, registryAuth string) error {
	opts := client.ImagePullOptions{RegistryAuth: registryAuth}
	resp, err := m.cli.ImagePull(ctx, ref, opts)
	if err != nil {
		return err
	}
	defer resp.Close()
	return resp.Wait(ctx)
}

// PruneResources reclaims unused Docker containers, images, volumes, or networks.
func (m *MobyEngine) PruneResources(ctx context.Context, kind string) (map[string]any, error) {
	switch kind {
	case "containers":
		res, err := m.cli.ContainerPrune(ctx, client.ContainerPruneOptions{})
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"kind":            kind,
			"deleted_count":   len(res.Report.ContainersDeleted),
			"space_reclaimed": res.Report.SpaceReclaimed,
			"report":          res.Report,
		}, nil
	case "images":
		res, err := m.cli.ImagePrune(ctx, client.ImagePruneOptions{})
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"kind":            kind,
			"deleted_count":   len(res.Report.ImagesDeleted),
			"space_reclaimed": res.Report.SpaceReclaimed,
			"report":          res.Report,
		}, nil
	case "volumes":
		res, err := m.cli.VolumePrune(ctx, client.VolumePruneOptions{})
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"kind":            kind,
			"deleted_count":   len(res.Report.VolumesDeleted),
			"space_reclaimed": res.Report.SpaceReclaimed,
			"report":          res.Report,
		}, nil
	case "networks":
		res, err := m.cli.NetworkPrune(ctx, client.NetworkPruneOptions{})
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"kind":            kind,
			"deleted_count":   len(res.Report.NetworksDeleted),
			"space_reclaimed": uint64(0),
			"report":          res.Report,
		}, nil
	default:
		return nil, fmt.Errorf("unsupported prune kind %q (want containers, images, volumes, or networks)", kind)
	}
}

func (m *MobyEngine) RemoveImage(ctx context.Context, id string, force bool) error {
	_, err := m.cli.ImageRemove(ctx, id, client.ImageRemoveOptions{Force: force})
	return err
}

func (m *MobyEngine) ListVolumes(ctx context.Context) ([]types.VolumeSummary, error) {
	res, err := m.cli.VolumeList(ctx, client.VolumeListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]types.VolumeSummary, 0, len(res.Items))
	for _, v := range res.Items {
		out = append(out, types.VolumeSummary{
			Name:       v.Name,
			Driver:     v.Driver,
			Mountpoint: v.Mountpoint,
			Labels:     v.Labels,
			Scope:      v.Scope,
		})
	}
	return out, nil
}

func (m *MobyEngine) CreateVolume(ctx context.Context, name, driver string) (types.VolumeSummary, error) {
	res, err := m.cli.VolumeCreate(ctx, client.VolumeCreateOptions{Name: name, Driver: driver})
	if err != nil {
		return types.VolumeSummary{}, err
	}
	return types.VolumeSummary{
		Name:       res.Volume.Name,
		Driver:     res.Volume.Driver,
		Mountpoint: res.Volume.Mountpoint,
		Labels:     res.Volume.Labels,
		Scope:      res.Volume.Scope,
	}, nil
}

func (m *MobyEngine) RemoveVolume(ctx context.Context, name string, force bool) error {
	_, err := m.cli.VolumeRemove(ctx, name, client.VolumeRemoveOptions{Force: force})
	return err
}

// BrowseContainerArchive uses Docker Archive API (CopyFromContainer) to list a directory or read a file safely.
func (m *MobyEngine) BrowseContainerArchive(ctx context.Context, containerID, targetPath string) ([]types.ArchiveEntry, []byte, error) {
	cleaned := path.Clean("/" + targetPath)
	res, err := m.cli.CopyFromContainer(ctx, containerID, client.CopyFromContainerOptions{SourcePath: cleaned})
	if err != nil {
		return nil, nil, err
	}
	defer res.Content.Close()

	tr := tar.NewReader(res.Content)
	entries := []types.ArchiveEntry{}
	var singleFile []byte
	const maxEntries = 2000
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, err
		}
		if len(entries) >= maxEntries {
			break
		}
		cleanName := strings.TrimPrefix(path.Clean("/"+hdr.Name), "/")
		if hdr.Typeflag == tar.TypeReg && (res.Stat.Mode.IsRegular() || cleanName == path.Base(cleaned)) {
			data, _ := io.ReadAll(io.LimitReader(tr, 2<<20))
			singleFile = data
		}
		entries = append(entries, types.ArchiveEntry{
			Name:  path.Base(hdr.Name),
			Path:  cleanName,
			IsDir: hdr.Typeflag == tar.TypeDir,
			Size:  hdr.Size,
			Mode:  fmt.Sprintf("%04o", hdr.Mode&0o7777),
		})
	}
	return entries, singleFile, nil
}

func (m *MobyEngine) WriteContainerArchiveFile(ctx context.Context, containerID, destDir, filename string, data []byte) error {
	if strings.ContainsAny(filename, "/\\\x00") || filename == "" || filename == ".." || filename == "." {
		return fmt.Errorf("invalid archive filename %q", filename)
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{
		Name: filename,
		Mode: 0o644,
		Size: int64(len(data)),
	}); err != nil {
		return err
	}
	if _, err := tw.Write(data); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	_, err := m.cli.CopyToContainer(ctx, containerID, client.CopyToContainerOptions{
		DestinationPath: path.Clean("/" + destDir),
		Content:         &buf,
	})
	return err
}

func (m *MobyEngine) ListNetworks(ctx context.Context) ([]types.NetworkSummary, error) {
	res, err := m.cli.NetworkList(ctx, client.NetworkListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]types.NetworkSummary, 0, len(res.Items))
	for _, n := range res.Items {
		out = append(out, types.NetworkSummary{
			ID:       n.ID,
			Name:     n.Name,
			Driver:   n.Driver,
			Scope:    n.Scope,
			Internal: n.Internal,
			Labels:   n.Labels,
		})
	}
	return out, nil
}

func (m *MobyEngine) CreateNetwork(ctx context.Context, name, driver string, internal bool) (string, error) {
	if driver == "" {
		driver = "bridge"
	}
	res, err := m.cli.NetworkCreate(ctx, name, client.NetworkCreateOptions{
		Driver:   driver,
		Internal: internal,
	})
	if err != nil {
		return "", err
	}
	return res.ID, nil
}

func (m *MobyEngine) RemoveNetwork(ctx context.Context, id string) error {
	_, err := m.cli.NetworkRemove(ctx, id, client.NetworkRemoveOptions{})
	return err
}

func (m *MobyEngine) ConnectNetwork(ctx context.Context, networkID, containerID string) error {
	_, err := m.cli.NetworkConnect(ctx, networkID, client.NetworkConnectOptions{Container: containerID})
	return err
}

func (m *MobyEngine) DisconnectNetwork(ctx context.Context, networkID, containerID string) error {
	_, err := m.cli.NetworkDisconnect(ctx, networkID, client.NetworkDisconnectOptions{Container: containerID, Force: true})
	return err
}

// DiscoverCLIStacks inspects running/stopped containers for com.docker.compose.project or Swarm namespace labels
// to seamlessly adopt CLI-started stacks without Limited Control lock-in.
func (m *MobyEngine) DiscoverCLIStacks(ctx context.Context) ([]types.Stack, error) {
	containers, err := m.ListContainers(ctx, true)
	if err != nil {
		return nil, err
	}
	seen := map[string]*types.Stack{}
	for _, c := range containers {
		proj := c.Labels["com.docker.compose.project"]
		if proj == "" {
			proj = c.Labels["com.docker.stack.namespace"]
		}
		if proj == "" {
			continue
		}
		if _, ok := seen[proj]; !ok {
			seen[proj] = &types.Stack{
				Name:           proj,
				DiskPath:       c.Labels["com.docker.compose.project.working_dir"],
				Status:         c.State,
				AdoptedFromCLI: true,
			}
		} else if c.State == "running" {
			seen[proj].Status = "running"
		}
	}
	out := make([]types.Stack, 0, len(seen))
	for _, s := range seen {
		out = append(out, *s)
	}
	return out, nil
}

// ListRecentEvents streams recent Docker Engine lifecycle events up to the current timestamp.
func (m *MobyEngine) ListRecentEvents(ctx context.Context, sinceMinutes int) ([]map[string]any, error) {
	if sinceMinutes <= 0 || sinceMinutes > 1440 {
		sinceMinutes = 60
	}
	now := time.Now()
	since := fmt.Sprintf("%d", now.Add(-time.Duration(sinceMinutes)*time.Minute).Unix())
	until := fmt.Sprintf("%d", now.Unix())

	evCtx, evCancel := context.WithCancel(ctx)
	defer evCancel()

	res := m.cli.Events(evCtx, client.EventsListOptions{
		Since: since,
		Until: until,
	})
	items := []map[string]any{}
	for {
		select {
		case msg, ok := <-res.Messages:
			if !ok {
				return items, nil
			}
			actorName := msg.Actor.Attributes["name"]
			if actorName == "" {
				actorName = msg.Actor.Attributes["image"]
			}
			items = append(items, map[string]any{
				"type":       string(msg.Type),
				"action":     string(msg.Action),
				"actor_id":   msg.Actor.ID,
				"actor_name": actorName,
				"scope":      msg.Scope,
				"time":       msg.Time,
			})
			if len(items) >= 200 {
				return items, nil
			}
		case err := <-res.Err:
			if err != nil && err.Error() != "EOF" {
				return items, nil
			}
			return items, nil
		case <-ctx.Done():
			return items, nil
		}
	}
}

// AuditLogDrivers inspects running/stopped containers and flags unbounded json-file logging configurations.
func AuditLogDrivers(ctx context.Context, eng EngineAPI) ([]hostops.LogDriverDiagnostic, error) {
	if eng == nil {
		return nil, fmt.Errorf("docker engine unavailable")
	}
	ctrs, err := eng.ListContainers(ctx, true)
	if err != nil {
		return nil, err
	}
	out := make([]hostops.LogDriverDiagnostic, 0, len(ctrs))
	limit := len(ctrs)
	if limit > 50 {
		limit = 50
	}
	for i := 0; i < limit; i++ {
		c := ctrs[i]
		insp, ierr := eng.InspectContainer(ctx, c.ID)
		if ierr != nil || insp.HostConfig == nil {
			continue
		}
		name := c.ID
		if len(c.Names) > 0 {
			name = strings.TrimPrefix(c.Names[0], "/")
		}
		diag := hostops.AuditLogDriver(name, insp.HostConfig.LogConfig.Type, insp.HostConfig.LogConfig.Config)
		out = append(out, diag)
	}
	return out, nil
}
