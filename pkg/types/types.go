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
	// PreviewOf and PreviewPR are set on reads for a pull request preview: the stack it belongs to and the PR number.
	PreviewOf string `json:"preview_of,omitempty"`
	PreviewPR int    `json:"preview_pr,omitempty"`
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

// EndpointSnapshot summarizes live workload & capacity telemetry for an infrastructure environment.
type EndpointSnapshot struct {
	RunningContainers int    `json:"running_containers"`
	StoppedContainers int    `json:"stopped_containers"`
	HealthyContainers int    `json:"healthy_containers"`
	StackCount        int    `json:"stack_count"`
	ImageCount        int    `json:"image_count"`
	VolumeCount       int    `json:"volume_count"`
	CPUCores          int    `json:"cpu_cores"`
	MemoryBytes       int64  `json:"memory_bytes"`
	Version           string `json:"version,omitempty"` // DockerVersion or KubernetesVersion
	Swarm             bool   `json:"swarm,omitempty"`
}

// EndpointGroup organizes infrastructure environments (e.g. Production, UAT, DevOps, Unassigned).
type EndpointGroup struct {
	ID               string   `json:"id"`
	OrgID            string   `json:"org_id"`
	Name             string   `json:"name"`
	Description      string   `json:"description"`
	Tags             []string `json:"tags"`
	PortainerConnID  string   `json:"portainer_conn_id,omitempty"`
	PortainerGroupID int      `json:"portainer_group_id,omitempty"`
	EndpointCount    int      `json:"endpoint_count"`
	CreatedAt        int64    `json:"created_at"`
}

// EndpointTag labels infrastructure environments for filtering and grouping.
type EndpointTag struct {
	ID              string `json:"id"`
	OrgID           string `json:"org_id"`
	Name            string `json:"name"`
	PortainerConnID string `json:"portainer_conn_id,omitempty"`
	PortainerTagID  int    `json:"portainer_tag_id,omitempty"`
	EndpointCount   int    `json:"endpoint_count"`
	CreatedAt       int64  `json:"created_at"`
}

// Endpoint represents a managed infrastructure environment (Docker Standalone/Swarm, Podman, Kubernetes, ACI, or Portainer-synced).
type Endpoint struct {
	ID                  string           `json:"id"`
	OrgID               string           `json:"org_id"`
	Name                string           `json:"name"`
	EnvType             string           `json:"env_type"`     // docker_standalone, docker_swarm, podman, kubernetes, aci
	ConnectMode         string           `json:"connect_mode"` // seaport_agent, portainer_agent, docker_api, socket, edge_agent, kubernetes_api, portainer_synced
	URL                 string           `json:"url"`
	PublicURL           string           `json:"public_url,omitempty"`
	GroupID             string           `json:"group_id"`
	GroupName           string           `json:"group_name"`
	Tags                []string         `json:"tags"`
	Status              string           `json:"status"` // online, offline, pending, unreachable
	TLSEnabled          bool             `json:"tls_enabled"`
	TLSSkipVerify       bool             `json:"tls_skip_verify"`
	TLSSecretID         string           `json:"-"`
	NodeID              string           `json:"node_id,omitempty"`
	PortainerConnID     string           `json:"portainer_conn_id,omitempty"`
	PortainerConnName   string           `json:"portainer_conn_name,omitempty"`
	PortainerEndpointID int              `json:"portainer_endpoint_id,omitempty"`
	Restricted          bool             `json:"restricted"`
	Snapshot            EndpointSnapshot `json:"snapshot"`
	LastCheckAt         int64            `json:"last_check_at,omitempty"`
	CreatedAt           int64            `json:"created_at"`
	UpdatedAt           int64            `json:"updated_at"`
}

// EndpointAccessPolicy grants per-endpoint role access to a user (Manage access).
type EndpointAccessPolicy struct {
	ID              string `json:"id"`
	EndpointID      string `json:"endpoint_id"`
	UserID          string `json:"user_id"`
	UserEmail       string `json:"user_email"`
	UserDisplayName string `json:"user_display_name"`
	Role            string `json:"role"` // endpoint_admin, operator, helpdesk, read_only
	CreatedAt       int64  `json:"created_at"`
}

// K8sNamespaceSummary describes a Kubernetes namespace returned from a Kubernetes endpoint.
type K8sNamespaceSummary struct {
	Name      string `json:"name"`
	Status    string `json:"status"`
	CreatedAt string `json:"created_at,omitempty"`
}

// K8sPodSummary describes a Kubernetes Pod returned from K8s CoreV1 API.
type K8sPodSummary struct {
	Name            string   `json:"name"`
	Namespace       string   `json:"namespace"`
	Phase           string   `json:"phase"`
	NodeName        string   `json:"node_name,omitempty"`
	PodIP           string   `json:"pod_ip,omitempty"`
	Restarts        int      `json:"restarts"`
	ReadyContainers int      `json:"ready_containers"`
	TotalContainers int      `json:"total_containers"`
	Images          []string `json:"images"`
	CreatedAt       string   `json:"created_at,omitempty"`
}

// K8sDeploymentSummary describes a Kubernetes Deployment returned from K8s AppsV1 API.
type K8sDeploymentSummary struct {
	Name              string   `json:"name"`
	Namespace         string   `json:"namespace"`
	Replicas          int      `json:"replicas"`
	ReadyReplicas     int      `json:"ready_replicas"`
	AvailableReplicas int      `json:"available_replicas"`
	Images            []string `json:"images"`
	CreatedAt         string   `json:"created_at,omitempty"`
}

// K8sServiceSummary describes a Kubernetes Service returned from K8s CoreV1 API.
type K8sServiceSummary struct {
	Name      string   `json:"name"`
	Namespace string   `json:"namespace"`
	Type      string   `json:"type"`
	ClusterIP string   `json:"cluster_ip"`
	Ports     []string `json:"ports"`
	CreatedAt string   `json:"created_at,omitempty"`
}

// K8sApplyResult reports the outcome for a single document applied via K8s YAML manifest apply.
type K8sApplyResult struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
	Action    string `json:"action"` // created, updated
}

// DiscoveredStack represents a live Compose/Swarm/Portainer stack detected on an environment.
type DiscoveredStack struct {
	Name             string   `json:"name"`
	Source           string   `json:"source"` // docker_compose, docker_swarm, portainer
	Status           string   `json:"status"` // running, partial, stopped
	DiskPath         string   `json:"disk_path,omitempty"`
	ConfigFiles      string   `json:"config_files,omitempty"`
	Services         []string `json:"services,omitempty"`
	ContainerCount   int      `json:"container_count"`
	RunningCount     int      `json:"running_count"`
	Managed          bool     `json:"managed"`
	ManagedStackID   string   `json:"managed_stack_id,omitempty"`
	PortainerConnID  string   `json:"portainer_conn_id,omitempty"`
	PortainerStackID int      `json:"portainer_stack_id,omitempty"`
	EndpointID       string   `json:"endpoint_id,omitempty"`
}

// RegistryItem describes a private OCI / Docker container registry entry (never exposes plaintext credentials).
type RegistryItem struct {
	ID            string `json:"id"`
	OrgID         string `json:"org_id"`
	Name          string `json:"name"`
	Provider      string `json:"provider"` // dockerhub, ghcr, harbor, gitlab, ecr, custom
	URL           string `json:"url"`
	Username      string `json:"username"`
	HasSecret     bool   `json:"has_secret"`
	TLSSkipVerify bool   `json:"tls_skip_verify"`
	CreatedAt     int64  `json:"created_at"`
	UpdatedAt     int64  `json:"updated_at"`
}

// DeploymentItem records a manual, GitOps, or Zone 3 build execution for a stack.
type DeploymentItem struct {
	ID          string `json:"id"`
	StackID     string `json:"stack_id"`
	TriggerType string `json:"trigger_type"`
	CommitSHA   string `json:"commit_sha,omitempty"`
	PRNumber    int    `json:"pr_number,omitempty"`
	Status      string `json:"status"`
	LogsText    string `json:"logs_text,omitempty"`
	CreatedAt   int64  `json:"created_at"`
	FinishedAt  int64  `json:"finished_at,omitempty"`
}
