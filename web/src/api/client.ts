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
