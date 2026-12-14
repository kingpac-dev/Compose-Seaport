package types

// Organization represents a top-level tenant workspace.
type Organization struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Slug      string `json:"slug"`
	CreatedAt int64  `json:"created_at"`
}

// Project groups environments and stacks under an organization.
type Project struct {
	ID        string `json:"id"`
	OrgID     string `json:"org_id"`
	Name      string `json:"name"`
	Slug      string `json:"slug"`
	CreatedAt int64  `json:"created_at"`
}

// Environment isolates runtime targets (e.g. dev, staging, prod) inside a project.
type Environment struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	Name      string `json:"name"`
	Slug      string `json:"slug"`
	CreatedAt int64  `json:"created_at"`
}

// Node represents a local, remote mTLS, build, or bridged Portainer host.
type Node struct {
	ID              string            `json:"id"`
	OrgID           string            `json:"org_id"`
	Name            string            `json:"name"`
	Role            string            `json:"role"`   // runtime, build, hybrid, portainer_bridge
	Status          string            `json:"status"` // pending, online, offline, degraded
	CertFingerprint string            `json:"cert_fingerprint,omitempty"`
	Metadata        map[string]string `json:"metadata,omitempty"`
	LastSeenAt      int64             `json:"last_seen_at,omitempty"`
}

// Stack represents a File-First Docker Compose stack managed on disk.
type Stack struct {
	ID              string   `json:"id"`
	EnvID           string   `json:"env_id"`
	NodeID          string   `json:"node_id"`
	Name            string   `json:"name"`
	ProjectSlug     string   `json:"project_slug"`
	DiskPath        string   `json:"disk_path"`
	GitRepoURL      string   `json:"git_repo_url,omitempty"`
	GitBranch       string   `json:"git_branch,omitempty"`
	WatchPaths      []string `json:"watch_paths,omitempty"`
	ProxyDriver     string   `json:"proxy_driver"`
	RolloutStrategy string   `json:"rollout_strategy"`
	Status          string   `json:"status"`
	AdoptedFromCLI  bool     `json:"adopted_from_cli,omitempty"`
	CreatedAt       int64    `json:"created_at"`
	UpdatedAt       int64    `json:"updated_at"`
}

// StackFiles represents the allowlisted files on disk for a stack.
type StackFiles struct {
	ComposeFilename string `json:"compose_filename"`
	ComposeYAML     string `json:"compose_yaml"`
	DotEnv          string `json:"dot_env"`
}

// EnvPrecedenceEntry describes an environment variable resolution source.
type EnvPrecedenceEntry struct {
	Service   string `json:"service"`
	Key       string `json:"key"`
	Value     string `json:"value"`
	Source    string `json:"source"` // dot_env, compose_env, os_env
	Overridden bool  `json:"overridden,omitempty"`
}

// TopologyGraph describes services, networks, and volumes for visualization.
type TopologyGraph struct {
	Nodes []TopologyNode `json:"nodes"`
	Edges []TopologyEdge `json:"edges"`
}

type TopologyNode struct {
	ID       string            `json:"id"`
	Kind     string            `json:"kind"` // service, network, volume
	Label    string            `json:"label"`
	Status   string            `json:"status,omitempty"`
	Internal bool              `json:"internal,omitempty"`
	Meta     map[string]string `json:"meta,omitempty"`
}

type TopologyEdge struct {
	ID     string `json:"id"`
	Source string `json:"source"`
	Target string `json:"target"`
	Kind   string `json:"kind"` // network, volume, depends_on
	Label  string `json:"label,omitempty"`
}

// ResolvedComposeResult is returned by seaport-compose config_resolved.
type ResolvedComposeResult struct {
	ResolvedYAML     string               `json:"resolved_yaml"`
	EnvPrecedence    []EnvPrecedenceEntry `json:"env_precedence"`
	Topology         TopologyGraph        `json:"topology"`
	PreFlightIssues  []PreFlightIssue     `json:"pre_flight_issues"`
	BindMountSources []string             `json:"bind_mount_sources"`
}

// PreFlightIssue flags static YAML incompatibilities before rollout.
type PreFlightIssue struct {
	Severity string `json:"severity"` // error, warning, info
	Service  string `json:"service,omitempty"`
	Field    string `json:"field"`
	Message  string `json:"message"`
}

// ServiceStatus represents a Compose service container state.
type ServiceStatus struct {
	Name       string   `json:"name"`
	Service    string   `json:"service"`
	State      string   `json:"state"`
	Health     string   `json:"health,omitempty"`
	Status     string   `json:"status"`
	Image      string   `json:"image"`
	Ports      []string `json:"ports,omitempty"`
	ContainerID string  `json:"container_id"`
}

// ContainerSummary describes a Docker container from Moby v29.
type ContainerSummary struct {
	ID         string            `json:"id"`
	Names      []string          `json:"names"`
	Image      string            `json:"image"`
	State      string            `json:"state"`
	Status     string            `json:"status"`
	Created    int64             `json:"created"`
	Labels     map[string]string `json:"labels,omitempty"`
	Ports      []PortBinding     `json:"ports,omitempty"`
	StackName  string            `json:"stack_name,omitempty"`
	WorkingDir string            `json:"working_dir,omitempty"`
}

type PortBinding struct {
	IP          string `json:"ip,omitempty"`
	PrivatePort uint16 `json:"private_port"`
	PublicPort  uint16 `json:"public_port,omitempty"`
	Type        string `json:"type"`
}

// ImageSummary describes a Docker image.
type ImageSummary struct {
	ID       string   `json:"id"`
	RepoTags []string `json:"repo_tags"`
	Size     int64    `json:"size"`
	Created  int64    `json:"created"`
}

// VolumeSummary describes a Docker volume.
type VolumeSummary struct {
	Name       string            `json:"name"`
	Driver     string            `json:"driver"`
	Mountpoint string            `json:"mountpoint"`
	Labels     map[string]string `json:"labels,omitempty"`
	Scope      string            `json:"scope"`
}

// NetworkSummary describes a Docker network.
type NetworkSummary struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Driver   string            `json:"driver"`
	Scope    string            `json:"scope"`
	Internal bool              `json:"internal"`
	Labels   map[string]string `json:"labels,omitempty"`
}

// ArchiveEntry represents a file or directory inside a Docker volume/container.
type ArchiveEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	IsDir bool   `json:"is_dir"`
	Size  int64  `json:"size"`
	Mode  string `json:"mode"`
}

// TelemetrySample captures Cgroups v2 & host resource metrics.
type TelemetrySample struct {
	NodeID           string  `json:"node_id"`
	ContainerID      string  `json:"container_id,omitempty"`
	Timestamp        int64   `json:"timestamp"`
	MemoryCurrent    uint64  `json:"memory_current"`
	MemoryInactive   uint64  `json:"memory_inactive_file"`
	MemoryActual     uint64  `json:"memory_actual"`
	MemoryShmem      uint64  `json:"memory_shmem"`
	ShmemRatioPct    float64 `json:"shmem_ratio_pct"`
	HighShmemAlert   bool    `json:"high_shmem_alert"`
	CPUNrPeriods     uint64  `json:"cpu_nr_periods"`
	CPUNrThrottled   uint64  `json:"cpu_nr_throttled"`
	CFSThrottlePct   float64 `json:"cfs_throttle_pct"`
	CFSThrottleAlert bool    `json:"cfs_throttle_alert"`
	DiskFreeBytes    uint64  `json:"disk_free_bytes,omitempty"`
	DiskTotalBytes   uint64  `json:"disk_total_bytes,omitempty"`
}

// RolloutEvent captures progress of a 4-step zero-downtime rolling update.
type RolloutEvent struct {
	StackID   string `json:"stack_id"`
	Step      string `json:"step"`   // preflight, parallel_start, healthcheck_gate, traffic_cutover, drain_cleanup, rollback, completed, failed
	Status    string `json:"status"` // running, ok, failed
	Message   string `json:"message"`
	Timestamp int64  `json:"timestamp"`
}

// PortainerConnection stores metadata for a linked Portainer.io server.
type PortainerConnection struct {
	ID        string `json:"id"`
	OrgID     string `json:"org_id"`
	Name      string `json:"name"`
	BaseURL   string `json:"base_url"`
	Status    string `json:"status"`
	CreatedAt int64  `json:"created_at"`
}

// MigrationIssue describes a finding from Portainer dry-run readiness audit.
type MigrationIssue struct {
	Severity string `json:"severity"` // blocker, warning, info
	Code     string `json:"code"`
	Message  string `json:"message"`
	Advice   string `json:"advice"`
}

// MigrationReport summarizes readiness to adopt a Portainer stack as File-First.
type MigrationReport struct {
	PortainerStackID int              `json:"portainer_stack_id"`
	StackName        string           `json:"stack_name"`
	EndpointID       int              `json:"endpoint_id"`
	Ready            bool             `json:"ready"`
	Score            int              `json:"score"`
	RelativeMounts   []string         `json:"relative_mounts,omitempty"`
	ExternalNetworks []string         `json:"external_networks,omitempty"`
	IsSwarm          bool             `json:"is_swarm"`
	Issues           []MigrationIssue `json:"issues"`
	ComposeYAML      string           `json:"compose_yaml"`
}

// TemplateItem describes a one-click app template (Dokploy TOML or Portainer v3 JSON).
type TemplateItem struct {
	ID          string             `json:"id"`
	Format      string             `json:"format"` // dokploy_toml, portainer_v3
	Name        string             `json:"name"`
	Description string             `json:"description"`
	Category    string             `json:"category"`
	Logo        string             `json:"logo,omitempty"`
	ComposeYAML string             `json:"compose_yaml"`
	Variables   []TemplateVariable `json:"variables,omitempty"`
}

type TemplateVariable struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	Default     string `json:"default"`
	Generator   string `json:"generator,omitempty"` // password:32, base64:32, jwt:32, domain
	Required    bool   `json:"required"`
	Description string `json:"description,omitempty"`
}

// AuditLog records an immutable control-plane action.
type AuditLog struct {
	ID           string `json:"id"`
	OrgID        string `json:"org_id"`
	ActorUserID  string `json:"actor_user_id"`
	ActorEmail   string `json:"actor_email"`
	ActorIP      string `json:"actor_ip"`
	Action       string `json:"action"`
	ResourceType string `json:"resource_type"`
	ResourceID   string `json:"resource_id"`
	DiffText     string `json:"diff_text,omitempty"`
	CreatedAt    int64  `json:"created_at"`
}
