export interface SetupStatus {
  initialized: boolean;
  kek_configured: boolean;
  db_driver: string;
  default_stacks_dir: string;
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
