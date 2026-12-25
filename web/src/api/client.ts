export interface SetupStatus {
  initialized: boolean;
  kek_configured: boolean;
  db_driver: string;
  default_stacks_dir: string;
  public_url?: string;
  oidc_enabled: boolean;
  oidc_provider?: string;
}

export interface Organization { id: string; name: string; slug: string; }
export interface Project { id: string; org_id: string; name: string; slug: string; }
export interface Environment { id: string; project_id: string; name: string; slug: string; }
export interface NodeItem {
  id: string;
  org_id: string;
  name: string;
  role: string;
  status: string;
  last_seen_at?: number;
  metadata?: Record<string, string>;
}

export interface StackItem {
  id: string;
  env_id: string;
  node_id: string;
  name: string;
  project_slug: string;
  disk_path: string;
  proxy_driver: string;
  rollout_strategy: string;
  status: string;
  adopted_from_cli?: boolean;
  updated_at: number;
  /** Set on a pull request preview: the stack it belongs to and the pull request number. */
  preview_of?: string;
  preview_pr?: number;
}

export interface StackFiles {
  compose_filename: string;
  compose_yaml: string;
  dot_env: string;
}

export interface TopologyGraphData {
  nodes: Array<{ id: string; kind: string; label: string; internal?: boolean; meta?: Record<string, string> }>;
  edges: Array<{ id: string; source: string; target: string; kind: string }>;
}

export interface ResolvedComposeResult {
  resolved_yaml: string;
  env_precedence: Array<{ service: string; key: string; value: string; source: string; overridden?: boolean }>;
  topology: TopologyGraphData;
  pre_flight_issues: Array<{ severity: string; service?: string; field: string; message: string }>;
  bind_mount_sources: string[];
}

export interface LogEvent {
  seq_id: number;
  stream: string;
  line: string;
  timestamp: number;
}

export interface EndpointSnapshot {
  running_containers: number;
  stopped_containers: number;
  healthy_containers: number;
  stack_count: number;
  image_count: number;
  volume_count: number;
  cpu_cores: number;
  memory_bytes: number;
  version?: string;
  swarm?: boolean;
}

export interface EndpointItem {
  id: string;
  org_id: string;
  name: string;
  env_type: 'docker_standalone' | 'docker_swarm' | 'podman' | 'kubernetes' | 'aci' | string;
  connect_mode: string;
  url: string;
  public_url?: string;
  group_id: string;
  group_name: string;
  tags: string[];
  status: string;
  tls_enabled: boolean;
  tls_skip_verify: boolean;
  node_id?: string;
  portainer_conn_id?: string;
  portainer_conn_name?: string;
  portainer_endpoint_id?: number;
  restricted: boolean;
  snapshot: EndpointSnapshot;
  last_check_at?: number;
  created_at: number;
  updated_at: number;
}

export interface EndpointGroupItem {
  id: string;
  org_id: string;
  name: string;
  description: string;
  tags: string[];
  portainer_conn_id?: string;
  portainer_group_id?: number;
  endpoint_count: number;
  created_at: number;
}

export interface EndpointTagItem {
  id: string;
  org_id: string;
  name: string;
  portainer_conn_id?: string;
  portainer_tag_id?: number;
  endpoint_count: number;
  created_at: number;
}

export interface EndpointAccessItem {
  id: string;
  endpoint_id: string;
  user_id: string;
  user_email: string;
  user_display_name: string;
  role: 'endpoint_admin' | 'operator' | 'helpdesk' | 'read_only' | string;
  created_at: number;
}

export interface WizardCommands {
  linux_wsl: string;
  windows_wcs: string;
  join_token?: string;
}

export interface K8sNamespaceItem {
  name: string;
  status: string;
  created_at?: string;
}

export interface K8sPodItem {
  name: string;
  namespace: string;
  phase: string;
  node_name?: string;
  pod_ip?: string;
  restarts: number;
  ready_containers: number;
  total_containers: number;
  images: string[];
  created_at?: string;
}

export interface K8sDeploymentItem {
  name: string;
  namespace: string;
  replicas: number;
  ready_replicas: number;
  available_replicas: number;
  images: string[];
  created_at?: string;
}

export interface K8sServiceItem {
  name: string;
  namespace: string;
  type: string;
  cluster_ip: string;
  ports: string[];
  created_at?: string;
}

export interface DiscoveredStack {
  name: string;
  source: string;
  status: string;
  disk_path?: string;
  config_files?: string;
  services?: string[];
  container_count: number;
  running_count: number;
  managed: boolean;
  managed_stack_id?: string;
  portainer_conn_id?: string;
  portainer_stack_id?: number;
  endpoint_id?: string;
}

export interface OIDCConfig {
  enabled: boolean;
  provider_name: string;
  issuer_url: string;
  client_id: string;
  client_secret?: string;
  redirect_url: string;
}

export interface GitSourceItem {
  id: string;
  stack_id: string;
  provider: string;
  repo_url: string;
  branch: string;
  watch_paths: string[];
  pr_preview_enabled: boolean;
  /** Preview variables are write-only; the API only reports whether some are stored. */
  has_preview_env?: boolean;
  created_at: number;
}

export interface BackupRunItem {
  id: string;
  config_id: string;
  stack_id: string;
  kind: string;
  status: string;
  snapshot_id: string;
  size_bytes: number;
  duration_ms: number;
  message: string;
  created_at: number;
}

export interface ProxyRouteItem {
  id: string;
  route_id?: string;
  stack_id: string;
  driver: string;
  domains: string[];
  upstream_addrs: string[];
  enable_tls: boolean;
  challenge_type: string;
  dns_provider: string;
  geo_region?: string;
  lb_policy?: string;
  health_path?: string;
  health_interval_sec?: number;
  failover_addrs?: string[];
}

export interface TelemetryHistoryPoint {
  sampled_at: number;
  memory_current: number;
  memory_actual: number;
  memory_shmem: number;
  shmem_ratio_pct: number;
  cfs_throttle_pct: number;
  disk_free_bytes: number;
  disk_total_bytes: number;
}

export interface FinOpsNodeReport {
  node_id: string;
  node_name: string;
  sample_count: number;
  window_days: number;
  mem_p50_bytes: number;
  mem_p95_bytes: number;
  mem_max_bytes: number;
  avg_shmem_ratio_pct: number;
  peak_cfs_throttle_pct: number;
  status: 'insufficient_data' | 'scale_up' | 'downsize' | 'right_sized' | string;
  suggested_mem_limit_mb: number;
  estimated_monthly_savings_usd: number;
  recommendation: string;
  compose_snippet: string;
}

export interface FinOpsSummary {
  org_id: string;
  window_days: number;
  total_estimated_monthly_savings_usd: number;
  nodes: FinOpsNodeReport[];
}

export interface TemplateVariable {
  name: string;
  label: string;
  default: string;
  description?: string;
  generator?: string;
}

export interface TemplateItem {
  id: string;
  format: string;
  name: string;
  description: string;
  category: string;
  logo?: string;
  compose_yaml: string;
  variables?: TemplateVariable[];
}

export interface RegistryItem {
  id: string;
  org_id: string;
  name: string;
  provider: string;
  url: string;
  username: string;
  has_secret: boolean;
  tls_skip_verify: boolean;
  created_at: number;
  updated_at: number;
}

export interface DeploymentItem {
  id: string;
  stack_id: string;
  trigger_type: string;
  commit_sha?: string;
  pr_number?: number;
  status: string;
  logs_text?: string;
  created_at: number;
  finished_at?: number;
}

export interface ContainerStatsSummary {
  cpu_percent: number;
  mem_usage_bytes: number;
  mem_limit_bytes: number;
  mem_percent: number;
  net_rx_bytes: number;
  net_tx_bytes: number;
  pids: number;
  raw?: Record<string, unknown>;
}

export interface DiagnosticFinding {
  severity: 'critical' | 'warning' | 'info' | string;
  code: string;
  title: string;
  detail: string;
  recommendation: string;
}

export interface DiagnosticsReport {
  engine: string;
  summary: string;
  findings: DiagnosticFinding[];
  llm_analysis?: string;
  llm_error?: string;
  analyzed_at: number;
}

export interface AIDiagnosticsConfig {
  enabled: boolean;
  provider: 'ollama' | 'openai_compatible' | string;
  base_url: string;
  model: string;
  api_key?: string;
  has_api_key?: boolean;
}

export interface APITokenItem {
  id: string;
  user_id: string;
  name: string;
  token_prefix: string;
  scope: 'full' | 'read_only' | 'metrics_only' | string;
  expires_at: number;
  last_used_at: number;
  created_at: number;
}

export interface StackRevisionItem {
  id: string;
  stack_id: string;
  revision_num: number;
  actor_email: string;
  message: string;
  compose_filename: string;
  compose_yaml: string;
  has_dot_env: boolean;
  created_at: number;
}

export async function apiFetch<T>(path: string, init?: RequestInit): Promise<T> {
  const token = localStorage.getItem('seaport_token');
  const headers: Record<string, string> = {
    ...(init?.headers as Record<string, string> | undefined),
  };
  if (init?.body && !headers['Content-Type']) {
    headers['Content-Type'] = 'application/json';
  }
  if (token && !headers['Authorization']) {
    headers['Authorization'] = `Bearer ${token}`;
  }
  const res = await fetch(path, { ...init, headers, credentials: 'include' });
  const text = await res.text();
  let data: unknown = null;
  if (text) {
    try {
      data = JSON.parse(text);
    } catch {
      data = text;
    }
  }
  if (!res.ok) {
    if (res.status === 401 && !path.startsWith('/api/v1/auth/login') && !path.startsWith('/api/v1/setup/')) {
      localStorage.removeItem('seaport_token');
    }
    const errMsg =
      typeof data === 'object' && data !== null && 'error' in data
        ? String((data as { error: string }).error)
        : `HTTP ${res.status}`;
    throw new Error(errMsg);
  }
  return data as T;
}

export function buildAuthWSURL(path: string): string {
  const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
  const token = localStorage.getItem('seaport_token') || '';
  const sep = path.includes('?') ? '&' : '?';
  return `${proto}//${window.location.host}${path}${token ? `${sep}token=${encodeURIComponent(token)}` : ''}`;
}

export function buildAuthSSEURL(path: string): string {
  const token = localStorage.getItem('seaport_token') || '';
  const sep = path.includes('?') ? '&' : '?';
  return `${path}${token ? `${sep}token=${encodeURIComponent(token)}` : ''}`;
}
