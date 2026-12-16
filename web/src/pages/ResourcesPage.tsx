import { Suspense, lazy, useEffect, useMemo, useRef, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Activity, ArrowDown, ArrowUp, Check, Copy, Download, FileCode2, FolderOpen, Globe, Network, Play, Plus, RotateCw, Search, ShieldAlert, Sparkles, Square, Terminal, Trash2, X } from 'lucide-react';
import { apiFetch, type ContainerStatsSummary, type DiagnosticsReport, type EndpointItem, type K8sDeploymentItem, type K8sNamespaceItem, type K8sPodItem, type K8sServiceItem } from '../api/client';
import { copyToClipboard } from '../api/clipboard';
import { useConfirm } from '../components/ConfirmDialog';
import { TableRowsSkeleton } from '../components/Skeleton';
import { useToast } from '../components/ToastProvider';
import { VirtualizedLogViewer } from '../components/VirtualizedLogViewer';
import { useI18n } from '../i18n';

const WebTerminal = lazy(() => import('../components/WebTerminal'));

function normalizeArchivePath(p: string): string {
  const cleaned = '/' + p.replace(/\\/g, '/').replace(/^\/+/, '').replace(/\/+$/, '');
  return cleaned === '' ? '/' : cleaned;
}

function parentArchivePath(p: string): string {
  const norm = normalizeArchivePath(p);
  if (norm === '/') return '/';
  const idx = norm.lastIndexOf('/');
  return idx <= 0 ? '/' : norm.slice(0, idx);
}

function resolveArchiveEntryPath(currentDir: string, entryPath: string): string {
  const normDir = normalizeArchivePath(currentDir);
  const rel = entryPath.replace(/^\/+/, '');
  if (!rel) return normDir;
  if (normDir === '/') return '/' + rel;
  const baseName = normDir.slice(normDir.lastIndexOf('/') + 1);
  if (rel === baseName || rel.startsWith(baseName + '/')) {
    const parent = parentArchivePath(normDir);
    return parent === '/' ? '/' + rel : `${parent}/${rel}`;
  }
  return `${normDir}/${rel}`;
}

interface Props {
  activeEndpoint?: EndpointItem | null;
  endpoints?: EndpointItem[];
  onSelectEndpoint?: (ep: EndpointItem | null) => void;
  onManageEndpoints?: () => void;
}

export function ResourcesPage({ activeEndpoint = null, endpoints = [], onSelectEndpoint, onManageEndpoints }: Props) {
  const { t } = useI18n();
  const toast = useToast();
  const confirm = useConfirm();
  const [tab, setTab] = useState<'containers' | 'images' | 'volumes' | 'networks' | 'events' | 'audit'>('containers');
  const [k8sTab, setK8sTab] = useState<'namespaces' | 'pods' | 'deployments' | 'services'>('pods');
  const [searchQuery, setSearchQuery] = useState('');
  const [containerFilter, setContainerFilter] = useState<'all' | 'running' | 'stopped' | 'unhealthy'>('all');
  const [sortCol, setSortCol] = useState<'name' | 'image' | 'state'>('name');
  const [sortDir, setSortDir] = useState<'asc' | 'desc'>('asc');
  const [scaleInputs, setScaleInputs] = useState<Record<string, string>>({});
  const [scalingDepKey, setScalingDepKey] = useState('');
  const [showK8sApply, setShowK8sApply] = useState(false);
  const [k8sApplyYAML, setK8sApplyYAML] = useState("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: app-config\n  namespace: default\ndata:\n  LOG_LEVEL: info\n");
  const [k8sApplying, setK8sApplying] = useState(false);
  const [uploadName, setUploadName] = useState('');
  const [uploadContent, setUploadContent] = useState('');
  const [ctrDiagReport, setCtrDiagReport] = useState<DiagnosticsReport | null>(null);
  const [ctrDiagLoading, setCtrDiagLoading] = useState(false);
  const [k8sNamespace, setK8sNamespace] = useState('');
  const [k8sPodLogs, setK8sPodLogs] = useState<{ ns: string; name: string; logs: string } | null>(null);
  const [inspectId, setInspectId] = useState('');
  const [inspectMode, setInspectMode] = useState<'logs' | 'terminal' | 'files' | 'inspect' | 'stats' | ''>('');
  const [inspectJSON, setInspectJSON] = useState('');
  const [copiedInspect, setCopiedInspect] = useState(false);
  const [portainerLogs, setPortainerLogs] = useState('');
  const [archivePath, setArchivePath] = useState('/');
  const [archiveRes, setArchiveRes] = useState<{ entries: Array<{ name: string; path: string; is_dir: boolean; size: number }>; content: string } | null>(null);
  const [scanResult, setScanResult] = useState<{ image: string; scanner: string; summary: string } | null>(null);
  const [netName, setNetName] = useState('');
  const [netInternal, setNetInternal] = useState(true);
  const [pullTag, setPullTag] = useState('');
  const [volName, setVolName] = useState('');
  const [volDriver, setVolDriver] = useState('local');

  const epId = activeEndpoint?.id || '';
  const epQS = epId ? `?endpoint_id=${encodeURIComponent(epId)}` : '';
  const isK8s = activeEndpoint?.env_type === 'kubernetes';
  const terminalUnsupported = Boolean(
    activeEndpoint?.portainer_conn_id ||
      (activeEndpoint?.node_id && activeEndpoint.node_id !== 'local-node')
  );
  const asyncSeqRef = useRef(0);

  useEffect(() => {
    asyncSeqRef.current += 1;
    setInspectId('');
    setInspectMode('');
    setInspectJSON('');
    setPortainerLogs('');
    setArchivePath('/');
    setArchiveRes(null);
    setScanResult(null);
    setK8sNamespace('');
    setK8sPodLogs(null);
  }, [epId]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setShowK8sApply(false);
        setInspectMode('');
        setInspectId('');
        setK8sPodLogs(null);
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  const statsQ = useQuery({
    queryKey: ['container_stats', epId, inspectId],
    queryFn: () =>
      apiFetch<ContainerStatsSummary>(
        `/api/v1/resources/containers/${encodeURIComponent(inspectId)}/stats${epQS}`
      ),
    enabled: !isK8s && inspectMode === 'stats' && !!inspectId,
    refetchInterval: 3000,
  });

  const ctrQ = useQuery({
    queryKey: ['containers', epId],
    queryFn: () => apiFetch<{ items: Array<{ id: string; names: string[]; image: string; state: string; status: string }>; docker_error?: string }>(`/api/v1/resources/containers${epQS}`),
    enabled: !isK8s,
  });
  const imgQ = useQuery({
    queryKey: ['images', epId],
    queryFn: () => apiFetch<{ items: Array<{ id: string; repo_tags: string[]; size: number }>; docker_error?: string }>(`/api/v1/resources/images${epQS}`),
    enabled: tab === 'images' && !isK8s,
  });
  const volQ = useQuery({
    queryKey: ['volumes', epId],
    queryFn: () => apiFetch<{ items: Array<{ name: string; driver: string; mountpoint: string }>; docker_error?: string }>(`/api/v1/resources/volumes${epQS}`),
    enabled: tab === 'volumes' && !isK8s,
  });
  const netQ = useQuery({
    queryKey: ['networks', epId],
    queryFn: () => apiFetch<{ items: Array<{ id: string; name: string; driver: string; internal: boolean }>; docker_error?: string }>(`/api/v1/resources/networks${epQS}`),
    enabled: tab === 'networks' && !isK8s,
  });
  const k8sNsQ = useQuery({
    queryKey: ['k8s_namespaces', epId],
    queryFn: () => apiFetch<{ items: K8sNamespaceItem[]; k8s_error?: string }>(`/api/v1/endpoints/${encodeURIComponent(epId)}/k8s/namespaces`),
    enabled: isK8s && !!epId,
  });
  const k8sPodsQ = useQuery({
    queryKey: ['k8s_pods', epId, k8sNamespace],
    queryFn: () => {
      const qs = k8sNamespace ? `?namespace=${encodeURIComponent(k8sNamespace)}` : '';
      return apiFetch<{ items: K8sPodItem[]; k8s_error?: string }>(`/api/v1/endpoints/${encodeURIComponent(epId)}/k8s/pods${qs}`);
    },
    enabled: isK8s && !!epId && k8sTab === 'pods',
  });
  const k8sDepsQ = useQuery({
    queryKey: ['k8s_deployments', epId, k8sNamespace],
    queryFn: () => {
      const qs = k8sNamespace ? `?namespace=${encodeURIComponent(k8sNamespace)}` : '';
      return apiFetch<{ items: K8sDeploymentItem[]; k8s_error?: string }>(`/api/v1/endpoints/${encodeURIComponent(epId)}/k8s/deployments${qs}`);
    },
    enabled: isK8s && !!epId && k8sTab === 'deployments',
  });
  const k8sSvcsQ = useQuery({
    queryKey: ['k8s_services', epId, k8sNamespace],
    queryFn: () => {
      const qs = k8sNamespace ? `?namespace=${encodeURIComponent(k8sNamespace)}` : '';
      return apiFetch<{ items: K8sServiceItem[]; k8s_error?: string }>(`/api/v1/endpoints/${encodeURIComponent(epId)}/k8s/services${qs}`);
    },
    enabled: isK8s && !!epId && k8sTab === 'services',
  });
  const eventsQ = useQuery({
    queryKey: ['events', epId],
    queryFn: () =>
      apiFetch<{ items: Array<{ type: string; action: string; actor_id: string; actor_name: string; scope: string; time: number }>; docker_error?: string }>(
        `/api/v1/resources/events${epQS ? `${epQS}&minutes=60` : '?minutes=60'}`
      ),
    enabled: !isK8s && tab === 'events',
  });
  const hostAuditQ = useQuery({
    queryKey: ['host_audit', epId],
    queryFn: () =>
      apiFetch<{
        host: Record<string, unknown>;
        log_drivers: Array<{ container_id: string; driver: string; max_size: string; healthy: boolean; recommendation: string }>;
        docker_error?: string;
      }>(`/api/v1/resources/host-audit${epQS}`),
    enabled: !isK8s && tab === 'audit',
  });

  async function actContainer(id: string, action: string) {
    if (action === 'remove') {
      const ok = await confirm({
        title: `Remove container "${id.slice(0, 12)}"?`,
        description: 'This stops and removes the container instance permanently.',
        confirmLabel: 'Remove Container',
        tone: 'danger',
      });
      if (!ok) return;
    }
    try {
      await apiFetch(`/api/v1/resources/containers/${encodeURIComponent(id)}/${action}${epQS}`, { method: 'POST' });
      if (action === 'remove' && inspectId === id) {
        setInspectId('');
        setInspectMode('');
      }
      toast.success(`Container ${action} completed.`);
      void ctrQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : `Container ${action} failed`);
    }
  }

  async function openInspect(cid: string) {
    const seq = ++asyncSeqRef.current;
    setInspectId(cid);
    setInspectMode('inspect');
    setInspectJSON('');
    setCtrDiagReport(null);
    try {
      const data = await apiFetch<unknown>(
        `/api/v1/resources/containers/${encodeURIComponent(cid)}/inspect${epQS}`
      );
      if (asyncSeqRef.current !== seq) return;
      setInspectJSON(JSON.stringify(data, null, 2));
    } catch (err) {
      if (asyncSeqRef.current !== seq) return;
      toast.error(err instanceof Error ? err.message : 'Failed to inspect container');
    }
  }

  async function pruneCurrentTab() {
    const ok = await confirm({
      title: `Prune unused ${tab}?`,
      description: `This will permanently delete unreferenced ${tab} on the active engine.`,
      confirmLabel: `Prune ${tab}`,
      tone: 'danger',
    });
    if (!ok) return;
    try {
      const res = await apiFetch<{ kind: string; deleted_count?: number; space_reclaimed?: number }>(
        `/api/v1/resources/prune${epQS}`,
        {
          method: 'POST',
          body: JSON.stringify({ kind: tab }),
        }
      );
      const mb = res.space_reclaimed ? ` (${(res.space_reclaimed / (1024 * 1024)).toFixed(1)} MB reclaimed)` : '';
      toast.success(`Pruned unused ${res.kind}: ${res.deleted_count ?? 0} removed${mb}.`);
      if (tab === 'containers') void ctrQ.refetch();
      else if (tab === 'images') void imgQ.refetch();
      else if (tab === 'volumes') void volQ.refetch();
      else void netQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : `Prune ${tab} failed`);
    }
  }

  async function openContainerLogs(cid: string) {
    const seq = ++asyncSeqRef.current;
    setInspectId(cid);
    setInspectMode('logs');
    setCtrDiagReport(null);
    if (epId && (activeEndpoint?.portainer_conn_id || activeEndpoint?.connect_mode !== 'socket')) {
      try {
        const res = await apiFetch<{ logs: string }>(`/api/v1/endpoints/${encodeURIComponent(epId)}/docker/containers/${encodeURIComponent(cid)}/logs?tail=200`);
        if (asyncSeqRef.current !== seq) return;
        setPortainerLogs(res.logs || '');
      } catch (err) {
        if (asyncSeqRef.current !== seq) return;
        setPortainerLogs('');
        toast.error(err instanceof Error ? err.message : 'Failed to load remote container logs');
      }
    } else {
      setPortainerLogs('');
    }
  }

  async function browseFiles(cid: string, p: string) {
    const seq = ++asyncSeqRef.current;
    const norm = normalizeArchivePath(p);
    setInspectId(cid);
    setInspectMode('files');
    setArchivePath(norm);
    try {
      const qs = new URLSearchParams({ path: norm });
      if (epId) qs.set('endpoint_id', epId);
      const res = await apiFetch<typeof archiveRes>(`/api/v1/resources/containers/${encodeURIComponent(cid)}/files?${qs.toString()}`);
      if (asyncSeqRef.current !== seq) return;
      setArchiveRes(res);
    } catch (err) {
      if (asyncSeqRef.current !== seq) return;
      toast.error(err instanceof Error ? err.message : 'Failed to browse container archive');
    }
  }

  async function writeContainerFile(e: React.FormEvent) {
    e.preventDefault();
    if (!inspectId || !uploadName.trim()) return;
    try {
      await apiFetch(`/api/v1/resources/containers/${encodeURIComponent(inspectId)}/files${epQS}`, {
        method: 'POST',
        body: JSON.stringify({ dir: archivePath, filename: uploadName.trim(), content: uploadContent }),
      });
      const writtenName = uploadName.trim();
      setUploadName('');
      setUploadContent('');
      toast.success(`Uploaded "${writtenName}" into ${archivePath}.`);
      void browseFiles(inspectId, archivePath);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to upload file to container archive');
    }
  }

  async function diagnoseContainerLogs() {
    if (!inspectId) return;
    setCtrDiagLoading(true);
    try {
      const report = await apiFetch<DiagnosticsReport>('/api/v1/diagnostics/analyze', {
        method: 'POST',
        body: JSON.stringify({
          endpoint_id: epId || undefined,
          container_id: inspectId,
          logs_text: portainerLogs || undefined,
        }),
      });
      setCtrDiagReport(report);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to diagnose container logs');
    } finally {
      setCtrDiagLoading(false);
    }
  }

  async function scanImg(tag: string) {
    try {
      const res = await apiFetch<typeof scanResult>('/api/v1/security/scan-image', {
        method: 'POST',
        body: JSON.stringify({ image: tag }),
      });
      setScanResult(res);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Image scan failed');
    }
  }

  async function pullImage(e: React.FormEvent) {
    e.preventDefault();
    if (!pullTag.trim()) return;
    try {
      await apiFetch(`/api/v1/resources/images/pull${epQS}`, {
        method: 'POST',
        body: JSON.stringify({ image: pullTag.trim() }),
      });
      toast.success(`Pulled image "${pullTag.trim()}".`);
      setPullTag('');
      void imgQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to pull image');
    }
  }

  async function removeImage(id: string, label: string) {
    const ok = await confirm({
      title: `Remove image "${label}"?`,
      description: 'Containers not currently using this image will no longer reference it locally.',
      confirmLabel: 'Remove Image',
      tone: 'danger',
    });
    if (!ok) return;
    try {
      await apiFetch(`/api/v1/resources/images/${encodeURIComponent(id)}${epQS}`, { method: 'DELETE' });
      toast.success(`Removed image "${label}".`);
      void imgQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to remove image');
    }
  }

  async function createVolume(e: React.FormEvent) {
    e.preventDefault();
    if (!volName.trim()) return;
    try {
      await apiFetch(`/api/v1/resources/volumes${epQS}`, {
        method: 'POST',
        body: JSON.stringify({ name: volName.trim(), driver: volDriver.trim() || 'local' }),
      });
      toast.success(`Created volume "${volName.trim()}".`);
      setVolName('');
      void volQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to create volume');
    }
  }

  async function removeVolume(name: string) {
    const ok = await confirm({
      title: `Remove volume "${name}"?`,
      description: 'Data persisted in this Docker volume will be permanently destroyed.',
      confirmLabel: 'Remove Volume',
      tone: 'danger',
    });
    if (!ok) return;
    try {
      await apiFetch(`/api/v1/resources/volumes/${encodeURIComponent(name)}${epQS}`, { method: 'DELETE' });
      toast.success(`Removed volume "${name}".`);
      void volQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to remove volume');
    }
  }

  async function createNetwork(e: React.FormEvent) {
    e.preventDefault();
    try {
      await apiFetch(`/api/v1/resources/networks${epQS}`, {
        method: 'POST',
        body: JSON.stringify({ name: netName, driver: 'bridge', internal: netInternal }),
      });
      toast.success(`Created network "${netName}".`);
      setNetName('');
      void netQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to create network');
    }
  }

  async function removeNetwork(id: string, name: string) {
    const ok = await confirm({
      title: `Remove network "${name}"?`,
      description: 'Remove this Docker network from the endpoint.',
      confirmLabel: 'Remove Network',
      tone: 'danger',
    });
    if (!ok) return;
    try {
      await apiFetch(`/api/v1/resources/networks/${encodeURIComponent(id)}${epQS}`, { method: 'DELETE' });
      toast.success(`Removed network "${name}".`);
      void netQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to remove network');
    }
  }

  function toggleSort(col: 'name' | 'image' | 'state') {
    if (sortCol === col) setSortDir((d) => (d === 'asc' ? 'desc' : 'asc'));
    else {
      setSortCol(col);
      setSortDir('asc');
    }
  }

  const normalizedQ = searchQuery.trim().toLowerCase();

  const visibleContainers = useMemo(() => {
    const raw = ctrQ.data?.items || [];
    const filtered = raw.filter((c) => {
      const state = (c.state || '').toLowerCase();
      const status = (c.status || '').toLowerCase();
      if (containerFilter === 'running' && state !== 'running') return false;
      if (containerFilter === 'stopped' && state === 'running') return false;
      if (containerFilter === 'unhealthy' && !status.includes('unhealthy')) return false;
      if (!normalizedQ) return true;
      return (
        (c.names || []).join(' ').toLowerCase().includes(normalizedQ) ||
        c.image.toLowerCase().includes(normalizedQ) ||
        state.includes(normalizedQ) ||
        status.includes(normalizedQ) ||
        c.id.toLowerCase().includes(normalizedQ)
      );
    });
    return [...filtered].sort((a, b) => {
      const aVal =
        sortCol === 'image' ? a.image : sortCol === 'state' ? a.state : (a.names?.[0] || a.id);
      const bVal =
        sortCol === 'image' ? b.image : sortCol === 'state' ? b.state : (b.names?.[0] || b.id);
      const cmp = aVal.localeCompare(bVal);
      return sortDir === 'asc' ? cmp : -cmp;
    });
  }, [ctrQ.data?.items, containerFilter, normalizedQ, sortCol, sortDir]);

  const activeInspectContainer = useMemo(
    () => (ctrQ.data?.items || []).find((c) => c.id === inspectId) || null,
    [ctrQ.data?.items, inspectId]
  );

  const visibleImages = useMemo(() => {
    const raw = imgQ.data?.items || [];
    if (!normalizedQ) return raw;
    return raw.filter((img) =>
      (img.repo_tags || []).join(' ').toLowerCase().includes(normalizedQ) ||
      img.id.toLowerCase().includes(normalizedQ)
    );
  }, [imgQ.data?.items, normalizedQ]);

  const visibleVolumes = useMemo(() => {
    const raw = volQ.data?.items || [];
    if (!normalizedQ) return raw;
    return raw.filter((v) =>
      v.name.toLowerCase().includes(normalizedQ) ||
      v.driver.toLowerCase().includes(normalizedQ) ||
      v.mountpoint.toLowerCase().includes(normalizedQ)
    );
  }, [volQ.data?.items, normalizedQ]);

  const visibleNetworks = useMemo(() => {
    const raw = netQ.data?.items || [];
    if (!normalizedQ) return raw;
    return raw.filter((n) =>
      n.name.toLowerCase().includes(normalizedQ) || n.driver.toLowerCase().includes(normalizedQ)
    );
  }, [netQ.data?.items, normalizedQ]);

  const visibleEvents = useMemo(() => {
    const raw = eventsQ.data?.items || [];
    if (!normalizedQ) return raw;
    return raw.filter((ev) =>
      `${ev.type} ${ev.action} ${ev.actor_name} ${ev.actor_id}`.toLowerCase().includes(normalizedQ)
    );
  }, [eventsQ.data?.items, normalizedQ]);

  const visiblePods = useMemo(() => {
    const raw = k8sPodsQ.data?.items || [];
    if (!normalizedQ) return raw;
    return raw.filter((p) =>
      `${p.namespace}/${p.name} ${p.phase} ${p.node_name || ''}`.toLowerCase().includes(normalizedQ)
    );
  }, [k8sPodsQ.data?.items, normalizedQ]);

  const visibleK8sDeps = useMemo(() => {
    const raw = k8sDepsQ.data?.items || [];
    if (!normalizedQ) return raw;
    return raw.filter((d) =>
      `${d.namespace}/${d.name} ${(d.images || []).join(' ')}`.toLowerCase().includes(normalizedQ)
    );
  }, [k8sDepsQ.data?.items, normalizedQ]);

  const visibleK8sSvcs = useMemo(() => {
    const raw = k8sSvcsQ.data?.items || [];
    if (!normalizedQ) return raw;
    return raw.filter((s) =>
      `${s.namespace}/${s.name} ${s.type || ''} ${s.cluster_ip || ''}`.toLowerCase().includes(normalizedQ)
    );
  }, [k8sSvcsQ.data?.items, normalizedQ]);

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h2 className="text-xl font-bold">{t.resources.title}</h2>
        <div className="flex flex-wrap items-center gap-2 text-xs">
          <div className="relative">
            <Search className="pointer-events-none absolute left-2.5 top-2 h-3.5 w-3.5 text-slate-400" />
            <input
              data-seaport-search
              type="text"
              value={searchQuery}
              onChange={(e) => setSearchQuery(e.target.value)}
              placeholder="Filter containers, images, pods..."
              className="seaport-input w-56 py-1 pl-8 pr-7 text-xs"
            />
            {searchQuery && (
              <button
                type="button"
                onClick={() => setSearchQuery('')}
                className="absolute right-2 top-1.5 text-slate-400 hover:text-slate-200"
                aria-label="Clear search"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            )}
          </div>
          <Globe className="h-4 w-4 text-cyan-400" />
          <select
            className="seaport-input w-auto py-1"
            value={epId}
            onChange={(e) => {
              const found = endpoints.find((x) => x.id === e.target.value) || null;
              onSelectEndpoint?.(found);
            }}
          >
            <option value="">Local Host Engine (default)</option>
            {endpoints.map((ep) => (
              <option key={ep.id} value={ep.id}>
                {ep.name} [{ep.group_name}] — {ep.url}
              </option>
            ))}
          </select>
          {onManageEndpoints && (
            <button type="button" onClick={onManageEndpoints} className="seaport-btn-secondary py-1">
              Manage Environments
            </button>
          )}
        </div>
      </div>

      {isK8s ? (
        <div className="seaport-card space-y-4 p-4 text-xs">
          <div className="flex flex-wrap items-center justify-between gap-3">
            <div className="flex items-center gap-2 text-sm font-semibold text-sky-300">
              <Network className="h-4 w-4" /> Kubernetes / K3s Cluster: {activeEndpoint?.name} ({activeEndpoint?.url})
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <select
                className="seaport-input w-auto py-1"
                value={k8sNamespace}
                onChange={(e) => setK8sNamespace(e.target.value)}
              >
                <option value="">All Namespaces</option>
                {(k8sNsQ.data?.items || []).map((ns) => (
                  <option key={ns.name} value={ns.name}>{ns.name}</option>
                ))}
              </select>
              {(['pods', 'deployments', 'services', 'namespaces'] as const).map((kt) => (
                <button
                  key={kt}
                  type="button"
                  onClick={() => setK8sTab(kt)}
                  className={`rounded-lg px-3 py-1 font-semibold capitalize ${
                    k8sTab === kt ? 'bg-cyan-500 text-slate-950' : 'bg-slate-800 text-slate-300'
                  }`}
                >
                  {kt}
                </button>
              ))}
              <button
                type="button"
                onClick={() => setShowK8sApply((v) => !v)}
                className="seaport-btn-primary py-1 text-xs"
              >
                <Plus className="h-3.5 w-3.5" /> Apply YAML
              </button>
            </div>
          </div>

          {showK8sApply && (
            <form
              onSubmit={async (e) => {
                e.preventDefault();
                setK8sApplying(true);
                try {
                  const res = await apiFetch<{ results: Array<{ kind: string; namespace?: string; name: string; action: string }> }>(
                    `/api/v1/endpoints/${encodeURIComponent(epId)}/k8s/apply`,
                    { method: 'POST', body: JSON.stringify({ namespace: k8sNamespace || 'default', manifest_yaml: k8sApplyYAML }) }
                  );
                  const summary = (res.results || []).map((r) => `${r.kind}/${r.name} (${r.action})`).join(', ');
                  toast.success(`Applied Kubernetes manifest(s): ${summary}`);
                  setShowK8sApply(false);
                  void k8sNsQ.refetch();
                  void k8sPodsQ.refetch();
                  void k8sDepsQ.refetch();
                  void k8sSvcsQ.refetch();
                } catch (err) {
                  toast.error(err instanceof Error ? err.message : 'Failed to apply Kubernetes YAML');
                } finally {
                  setK8sApplying(false);
                }
              }}
              className="space-y-2 rounded-lg border border-cyan-500/30 bg-slate-950 p-3"
            >
              <div className="flex items-center justify-between text-xs text-slate-300">
                <span className="font-semibold">Apply Multi-Document Kubernetes YAML (Namespace, ConfigMap, Service, Pod, Deployment, StatefulSet, Ingress, CronJob)</span>
                <button type="button" onClick={() => setShowK8sApply(false)} className="text-slate-400 hover:text-slate-200">Close</button>
              </div>
              <textarea
                className="seaport-input h-36 font-mono text-xs"
                required
                value={k8sApplyYAML}
                onChange={(e) => setK8sApplyYAML(e.target.value)}
              />
              <button type="submit" disabled={k8sApplying} className="seaport-btn-primary py-1.5 text-xs disabled:opacity-50">
                {k8sApplying ? 'Applying...' : 'Apply to Cluster'}
              </button>
            </form>
          )}

          {(k8sNsQ.data?.k8s_error || k8sPodsQ.data?.k8s_error || k8sDepsQ.data?.k8s_error || k8sSvcsQ.data?.k8s_error) && (
            <div className="rounded border border-amber-500/30 bg-amber-500/10 p-2.5 text-amber-200">
              {k8sNsQ.data?.k8s_error || k8sPodsQ.data?.k8s_error || k8sDepsQ.data?.k8s_error || k8sSvcsQ.data?.k8s_error}
            </div>
          )}

          {k8sTab === 'namespaces' && (
            <table className="w-full text-left">
              <thead className="border-b border-slate-800 text-slate-400">
                <tr>
                  <th className="py-2">Namespace</th>
                  <th>Status</th>
                  <th>Created</th>
                </tr>
              </thead>
              <tbody>
                {(k8sNsQ.data?.items || []).map((ns) => (
                  <tr key={ns.name} className="border-b border-slate-900">
                    <td className="py-2 font-mono font-semibold text-slate-200">{ns.name}</td>
                    <td><span className="rounded bg-emerald-500/15 px-2 py-0.5 text-emerald-300">{ns.status}</span></td>
                    <td className="text-slate-400">{ns.created_at || '-'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}

          {k8sTab === 'pods' && (
            <div className="space-y-3">
              {k8sPodsQ.isLoading ? (
                <TableRowsSkeleton rows={5} cols={6} />
              ) : (
                <div className="overflow-x-auto">
                  <table className="w-full text-left">
                    <thead className="border-b border-slate-800 text-slate-400">
                      <tr>
                        <th className="py-2">Pod</th>
                        <th>Namespace</th>
                        <th>Phase</th>
                        <th>Ready</th>
                        <th>Restarts</th>
                        <th>Node / IP</th>
                        <th className="text-right">Actions</th>
                      </tr>
                    </thead>
                    <tbody>
                      {visiblePods.map((p) => (
                        <tr key={`${p.namespace}/${p.name}`} className="border-b border-slate-900">
                          <td className="py-2 font-mono font-semibold text-slate-200">{p.name}</td>
                          <td className="text-cyan-300">{p.namespace}</td>
                          <td>
                            <span className={`rounded px-2 py-0.5 text-[10px] ${
                              p.phase === 'Running' ? 'bg-emerald-500/15 text-emerald-300' : 'bg-amber-500/15 text-amber-300'
                            }`}>{p.phase}</span>
                          </td>
                          <td className="tabular-nums">{p.ready_containers}/{p.total_containers}</td>
                          <td className="tabular-nums">{p.restarts}</td>
                          <td className="font-mono text-slate-400">{p.node_name || '-'} ({p.pod_ip || '-'})</td>
                          <td className="flex justify-end gap-1.5 py-2">
                            <button
                              type="button"
                              onClick={async () => {
                                try {
                                  const res = await apiFetch<{ logs: string }>(
                                    `/api/v1/endpoints/${encodeURIComponent(epId)}/k8s/pods/${encodeURIComponent(p.namespace)}/${encodeURIComponent(p.name)}/logs?tail=200`
                                  );
                                  setK8sPodLogs({ ns: p.namespace, name: p.name, logs: res.logs || '(no logs)' });
                                } catch (err) {
                                  toast.error(err instanceof Error ? err.message : 'Failed to fetch pod logs');
                                }
                              }}
                              className="seaport-btn-secondary px-2 py-1"
                            >
                              Logs
                            </button>
                            <button
                              type="button"
                              onClick={async () => {
                                const ok = await confirm({
                                  title: `Delete/Restart pod "${p.namespace}/${p.name}"?`,
                                  description: 'Kubernetes will terminate the pod and reschedule it if owned by a Deployment/ReplicaSet.',
                                  confirmLabel: 'Delete Pod',
                                  tone: 'danger',
                                });
                                if (!ok) return;
                                try {
                                  await apiFetch(
                                    `/api/v1/endpoints/${encodeURIComponent(epId)}/k8s/pods/${encodeURIComponent(p.namespace)}/${encodeURIComponent(p.name)}`,
                                    { method: 'DELETE' }
                                  );
                                  toast.success(`Deleted pod ${p.namespace}/${p.name}.`);
                                  void k8sPodsQ.refetch();
                                } catch (err) {
                                  toast.error(err instanceof Error ? err.message : 'Failed to delete pod');
                                }
                              }}
                              className="seaport-btn-danger px-2 py-1"
                              title="Delete / Restart Pod"
                            >
                              <Trash2 className="h-3 w-3" />
                            </button>
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
              {k8sPodLogs && (
                <div className="space-y-1">
                  <div className="flex items-center justify-between">
                    <span className="font-mono font-semibold text-slate-300">Pod Logs: {k8sPodLogs.ns}/{k8sPodLogs.name}</span>
                    <button type="button" onClick={() => setK8sPodLogs(null)} className="text-slate-400 hover:text-slate-200">Close</button>
                  </div>
                  <pre className="max-h-72 overflow-auto rounded-lg border border-slate-800 bg-slate-950 p-3 font-mono text-emerald-300">
                    {k8sPodLogs.logs}
                  </pre>
                </div>
              )}
            </div>
          )}

          {k8sTab === 'deployments' && (
            <div className="overflow-x-auto">
              {k8sDepsQ.isLoading ? (
                <TableRowsSkeleton rows={4} cols={5} />
              ) : (
                <table className="w-full text-left">
                  <thead className="border-b border-slate-800 text-slate-400">
                    <tr>
                      <th className="py-2">Deployment</th>
                      <th>Namespace</th>
                      <th>Ready / Replicas</th>
                      <th>Images</th>
                      <th className="text-right">Scale</th>
                    </tr>
                  </thead>
                  <tbody>
                    {visibleK8sDeps.map((d) => {
                      const key = `${d.namespace}/${d.name}`;
                      const desired = scaleInputs[key] ?? String(d.replicas);
                      return (
                        <tr key={key} className="border-b border-slate-900">
                          <td className="py-2 font-mono font-semibold text-slate-200">{d.name}</td>
                          <td className="text-cyan-300">{d.namespace}</td>
                          <td className="tabular-nums">{d.ready_replicas} / {d.replicas} (avail {d.available_replicas})</td>
                          <td className="font-mono text-slate-400">{(d.images || []).join(', ') || '-'}</td>
                          <td className="py-2">
                            <div className="flex items-center justify-end gap-1.5">
                              <input
                                type="number"
                                min={0}
                                max={100}
                                value={desired}
                                onChange={(e) => setScaleInputs((prev) => ({ ...prev, [key]: e.target.value }))}
                                className="seaport-input w-16 py-1 text-center tabular-nums"
                              />
                              <button
                                type="button"
                                disabled={scalingDepKey === key}
                                onClick={async () => {
                                  const replicas = Number(desired);
                                  if (!Number.isInteger(replicas) || replicas < 0 || replicas > 100) {
                                    toast.error('Replicas must be an integer between 0 and 100.');
                                    return;
                                  }
                                  setScalingDepKey(key);
                                  try {
                                    await apiFetch(
                                      `/api/v1/endpoints/${encodeURIComponent(epId)}/k8s/deployments/${encodeURIComponent(d.namespace)}/${encodeURIComponent(d.name)}/scale`,
                                      { method: 'PATCH', body: JSON.stringify({ replicas }) }
                                    );
                                    toast.success(`Scaled ${key} to ${replicas} replica(s).`);
                                    void k8sDepsQ.refetch();
                                  } catch (err) {
                                    toast.error(err instanceof Error ? err.message : `Failed to scale ${key}`);
                                  } finally {
                                    setScalingDepKey('');
                                  }
                                }}
                                className="seaport-btn-secondary px-2 py-1 text-cyan-300 disabled:opacity-50"
                              >
                                {scalingDepKey === key ? '...' : 'Scale'}
                              </button>
                            </div>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              )}
            </div>
          )}

          {k8sTab === 'services' && (
            <div className="overflow-x-auto">
              {k8sSvcsQ.isLoading ? (
                <TableRowsSkeleton rows={4} cols={5} />
              ) : (
                <table className="w-full text-left">
                  <thead className="border-b border-slate-800 text-slate-400">
                    <tr>
                      <th className="py-2">Service</th>
                      <th>Namespace</th>
                      <th>Type</th>
                      <th>Cluster IP</th>
                      <th>Ports</th>
                    </tr>
                  </thead>
                  <tbody>
                    {visibleK8sSvcs.map((svc) => (
                      <tr key={`${svc.namespace}/${svc.name}`} className="border-b border-slate-900">
                        <td className="py-2 font-mono font-semibold text-slate-200">{svc.name}</td>
                        <td className="text-cyan-300">{svc.namespace}</td>
                        <td><span className="rounded bg-slate-800 px-2 py-0.5 text-[10px] text-slate-300">{svc.type || 'ClusterIP'}</span></td>
                        <td className="font-mono text-slate-300 tabular-nums">{svc.cluster_ip || '-'}</td>
                        <td className="font-mono text-emerald-300">{(svc.ports || []).join(', ') || '-'}</td>
                      </tr>
                    ))}
                    {visibleK8sSvcs.length === 0 && (
                      <tr>
                        <td colSpan={5} className="py-4 text-center text-slate-400">No Kubernetes services found.</td>
                      </tr>
                    )}
                  </tbody>
                </table>
              )}
            </div>
          )}
        </div>
      ) : (
        <>
          {(ctrQ.data?.docker_error || imgQ.data?.docker_error || volQ.data?.docker_error || netQ.data?.docker_error || eventsQ.data?.docker_error || hostAuditQ.data?.docker_error) && (
            <div className="rounded-lg border border-amber-500/30 bg-amber-500/10 p-3 text-xs text-amber-200">
              Docker Engine status: {ctrQ.data?.docker_error || imgQ.data?.docker_error || volQ.data?.docker_error || netQ.data?.docker_error || eventsQ.data?.docker_error || hostAuditQ.data?.docker_error}
            </div>
          )}

      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap gap-2">
          {(['containers', 'images', 'volumes', 'networks', 'events', 'audit'] as const).map((k) => (
            <button
              key={k}
              type="button"
              onClick={() => setTab(k)}
              className={`rounded-lg px-3.5 py-2 text-xs font-semibold ${tab === k ? 'bg-cyan-500 text-slate-950' : 'bg-slate-800 text-slate-300'}`}
            >
              {k === 'events' ? 'Events' : k === 'audit' ? 'Host Audit' : t.resources[k]}
            </button>
          ))}
        </div>
        {(tab === 'containers' || tab === 'images' || tab === 'volumes' || tab === 'networks') && (
          <button
            type="button"
            onClick={pruneCurrentTab}
            className="seaport-btn-secondary py-1.5 text-xs text-amber-300"
          >
            <Sparkles className="h-3.5 w-3.5" /> Prune Unused {t.resources[tab]}
          </button>
        )}
      </div>

      {tab === 'containers' && (
        <div className="space-y-4">
          <div className="seaport-card space-y-3 p-4">
            <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
              <div className="flex flex-wrap items-center gap-1 rounded-lg border border-slate-800 bg-slate-950/70 p-0.5">
                {(['all', 'running', 'stopped', 'unhealthy'] as const).map((st) => (
                  <button
                    key={st}
                    type="button"
                    onClick={() => setContainerFilter(st)}
                    className={`rounded-md px-2.5 py-1 capitalize transition ${
                      containerFilter === st ? 'bg-cyan-500/20 text-cyan-200 font-semibold' : 'text-slate-400 hover:text-slate-200'
                    }`}
                  >
                    {st}
                  </button>
                ))}
              </div>
              <span className="font-mono text-slate-400 tabular-nums">
                {visibleContainers.length} / {(ctrQ.data?.items || []).length} containers
              </span>
            </div>
            {ctrQ.isLoading ? (
              <TableRowsSkeleton rows={5} cols={4} />
            ) : (
              <div className="overflow-x-auto">
                <table className="w-full text-left text-xs">
                  <thead className="border-b border-slate-800 text-slate-400">
                    <tr>
                      <th className="py-2" aria-sort={sortCol === 'name' ? (sortDir === 'asc' ? 'ascending' : 'descending') : 'none'}>
                        <button type="button" onClick={() => toggleSort('name')} className="inline-flex items-center gap-1 hover:text-slate-200">
                          Name {sortCol === 'name' && (sortDir === 'asc' ? <ArrowUp className="h-3 w-3" /> : <ArrowDown className="h-3 w-3" />)}
                        </button>
                      </th>
                      <th aria-sort={sortCol === 'image' ? (sortDir === 'asc' ? 'ascending' : 'descending') : 'none'}>
                        <button type="button" onClick={() => toggleSort('image')} className="inline-flex items-center gap-1 hover:text-slate-200">
                          Image {sortCol === 'image' && (sortDir === 'asc' ? <ArrowUp className="h-3 w-3" /> : <ArrowDown className="h-3 w-3" />)}
                        </button>
                      </th>
                      <th aria-sort={sortCol === 'state' ? (sortDir === 'asc' ? 'ascending' : 'descending') : 'none'}>
                        <button type="button" onClick={() => toggleSort('state')} className="inline-flex items-center gap-1 hover:text-slate-200">
                          State / Status {sortCol === 'state' && (sortDir === 'asc' ? <ArrowUp className="h-3 w-3" /> : <ArrowDown className="h-3 w-3" />)}
                        </button>
                      </th>
                      <th className="text-right">Actions</th>
                    </tr>
                  </thead>
                  <tbody>
                    {visibleContainers.map((c) => {
                      const st = (c.state || '').toLowerCase();
                      const statusLower = (c.status || '').toLowerCase();
                      const isUnhealthy = statusLower.includes('unhealthy');
                      const stateBadgeCls = isUnhealthy
                        ? 'border border-amber-500/40 bg-amber-500/15 text-amber-300'
                        : st === 'running'
                        ? 'border border-emerald-500/30 bg-emerald-500/15 text-emerald-300'
                        : st === 'paused' || st === 'restarting'
                        ? 'border border-amber-500/30 bg-amber-500/15 text-amber-300'
                        : st === 'dead' || st === 'removing'
                        ? 'border border-rose-500/30 bg-rose-500/15 text-rose-300'
                        : 'border border-slate-700 bg-slate-800 text-slate-300';
                      const isInspected = inspectId === c.id;
                      return (
                        <tr
                          key={c.id}
                          className={`border-b border-slate-900 transition ${
                            isInspected ? 'bg-cyan-500/10' : 'hover:bg-slate-800/40'
                          }`}
                        >
                          <td className="py-2.5 font-medium text-slate-200">
                            {(c.names || []).join(', ') || c.id.slice(0, 12)}
                          </td>
                          <td className="font-mono text-slate-400">{c.image}</td>
                          <td>
                            <div className="flex flex-wrap items-center gap-1.5">
                              <span className={`rounded px-2 py-0.5 text-[10px] font-semibold ${stateBadgeCls}`}>
                                {c.state}
                              </span>
                              {c.status && <span className="text-[11px] text-slate-400">{c.status}</span>}
                            </div>
                          </td>
                          <td className="flex justify-end gap-1.5 py-2">
                            <button type="button" onClick={() => void actContainer(c.id, 'start')} title="Start" className="seaport-btn-secondary px-2 py-1"><Play className="h-3 w-3" /></button>
                            <button type="button" onClick={() => void actContainer(c.id, 'stop')} title="Stop" className="seaport-btn-secondary px-2 py-1"><Square className="h-3 w-3" /></button>
                            <button type="button" onClick={() => void actContainer(c.id, 'restart')} title="Restart" className="seaport-btn-secondary px-2 py-1"><RotateCw className="h-3 w-3" /></button>
                            <button type="button" onClick={() => void openContainerLogs(c.id)} className="seaport-btn-secondary px-2 py-1">Logs</button>
                            <button type="button" onClick={() => { setInspectId(c.id); setInspectMode('stats'); }} title="Live Stats" className="seaport-btn-secondary px-2 py-1"><Activity className="h-3 w-3 text-emerald-400" /></button>
                            <button type="button" onClick={() => void openInspect(c.id)} title="Inspect JSON" className="seaport-btn-secondary px-2 py-1"><FileCode2 className="h-3 w-3 text-sky-400" /></button>
                            <button
                              type="button"
                              disabled={terminalUnsupported}
                              onClick={() => { setInspectId(c.id); setInspectMode('terminal'); }}
                              title={terminalUnsupported ? 'Interactive PTY terminal requires a local socket or direct TCP Docker API endpoint' : 'Terminal'}
                              className="seaport-btn-secondary px-2 py-1 disabled:cursor-not-allowed disabled:opacity-40"
                            >
                              <Terminal className="h-3 w-3" />
                            </button>
                            <button type="button" onClick={() => void browseFiles(c.id, '/')} title="Files" className="seaport-btn-secondary px-2 py-1"><FolderOpen className="h-3 w-3" /></button>
                            <button type="button" onClick={() => void actContainer(c.id, 'remove')} title="Remove" className="seaport-btn-danger px-2 py-1"><Trash2 className="h-3 w-3" /></button>
                          </td>
                        </tr>
                      );
                    })}
                    {visibleContainers.length === 0 && (
                      <tr>
                        <td colSpan={4} className="py-6 text-center text-slate-400">No containers match current filter.</td>
                      </tr>
                    )}
                  </tbody>
                </table>
              </div>
            )}
          </div>

          {inspectId && inspectMode && (
            <div className="sticky top-2 z-20 flex flex-wrap items-center justify-between gap-2 rounded-xl border border-cyan-500/40 bg-slate-900/95 px-4 py-2.5 text-xs shadow-xl backdrop-blur-md">
              <div className="flex flex-wrap items-center gap-2">
                <span className="font-semibold text-cyan-200">
                  Inspector: {(activeInspectContainer?.names || []).join(', ') || inspectId.slice(0, 12)}
                </span>
                <span className="font-mono text-[10px] text-slate-400">{inspectId.slice(0, 12)}</span>
              </div>
              <div className="flex flex-wrap items-center gap-1.5">
                <button
                  type="button"
                  onClick={() => void openContainerLogs(inspectId)}
                  className={`rounded-lg px-2.5 py-1 font-medium ${inspectMode === 'logs' ? 'bg-cyan-500 text-slate-950' : 'bg-slate-800 text-slate-300 hover:bg-slate-700'}`}
                >
                  Logs
                </button>
                <button
                  type="button"
                  disabled={terminalUnsupported}
                  onClick={() => setInspectMode('terminal')}
                  className={`rounded-lg px-2.5 py-1 font-medium disabled:opacity-40 ${inspectMode === 'terminal' ? 'bg-cyan-500 text-slate-950' : 'bg-slate-800 text-slate-300 hover:bg-slate-700'}`}
                >
                  Terminal
                </button>
                <button
                  type="button"
                  onClick={() => setInspectMode('stats')}
                  className={`rounded-lg px-2.5 py-1 font-medium ${inspectMode === 'stats' ? 'bg-cyan-500 text-slate-950' : 'bg-slate-800 text-slate-300 hover:bg-slate-700'}`}
                >
                  Stats
                </button>
                <button
                  type="button"
                  onClick={() => void browseFiles(inspectId, archivePath || '/')}
                  className={`rounded-lg px-2.5 py-1 font-medium ${inspectMode === 'files' ? 'bg-cyan-500 text-slate-950' : 'bg-slate-800 text-slate-300 hover:bg-slate-700'}`}
                >
                  Files
                </button>
                <button
                  type="button"
                  onClick={() => void openInspect(inspectId)}
                  className={`rounded-lg px-2.5 py-1 font-medium ${inspectMode === 'inspect' ? 'bg-cyan-500 text-slate-950' : 'bg-slate-800 text-slate-300 hover:bg-slate-700'}`}
                >
                  Inspect
                </button>
                <button
                  type="button"
                  onClick={() => { setInspectId(''); setInspectMode(''); }}
                  title="Close Inspector (Esc)"
                  className="ml-1 rounded-lg border border-slate-700 p-1 text-slate-400 hover:text-slate-200"
                >
                  <X className="h-3.5 w-3.5" />
                </button>
              </div>
            </div>
          )}

          {inspectId && inspectMode === 'stats' && (
            <div className="seaport-card space-y-3 p-4 text-xs">
              <div className="flex items-center justify-between">
                <span className="font-semibold text-slate-100">
                  Live Container Stats ({inspectId.slice(0, 12)}) — auto-refreshing every 3s
                </span>
                <span className="tabular-nums text-slate-400">PIDs: {statsQ.data?.pids ?? 0}</span>
              </div>
              {statsQ.data ? (
                <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                  <div className="rounded-lg border border-slate-800 bg-slate-950/70 p-3">
                    <div className="text-slate-400">CPU Usage</div>
                    <div className="mt-1 text-xl font-bold tabular-nums text-cyan-300">{Number(statsQ.data.cpu_percent ?? 0).toFixed(2)}%</div>
                    <div className="mt-2 h-1.5 w-full overflow-hidden rounded-full bg-slate-800">
                      <div
                        className="h-full rounded-full bg-cyan-400 transition-all"
                        style={{ width: `${Math.min(100, Math.max(0, Number(statsQ.data.cpu_percent ?? 0)))}%` }}
                      />
                    </div>
                  </div>
                  <div className="rounded-lg border border-slate-800 bg-slate-950/70 p-3">
                    <div className="text-slate-400">Memory Usage</div>
                    <div className="mt-1 text-xl font-bold tabular-nums text-emerald-300">
                      {(Number(statsQ.data.mem_usage_bytes ?? 0) / (1024 * 1024)).toFixed(1)} MB
                      <span className="ml-1.5 text-xs font-normal text-slate-400">({Number(statsQ.data.mem_percent ?? 0).toFixed(1)}%)</span>
                    </div>
                    <div className="mt-2 h-1.5 w-full overflow-hidden rounded-full bg-slate-800">
                      <div
                        className="h-full rounded-full bg-emerald-400 transition-all"
                        style={{ width: `${Math.min(100, Math.max(0, Number(statsQ.data.mem_percent ?? 0)))}%` }}
                      />
                    </div>
                  </div>
                  <div className="rounded-lg border border-slate-800 bg-slate-950/70 p-3">
                    <div className="text-slate-400">Network I/O</div>
                    <div className="mt-1 font-mono text-sm font-semibold tabular-nums text-sky-300">
                      RX {(Number(statsQ.data.net_rx_bytes ?? 0) / 1024).toFixed(1)} KB / TX {(Number(statsQ.data.net_tx_bytes ?? 0) / 1024).toFixed(1)} KB
                    </div>
                  </div>
                </div>
              ) : (
                <div className="text-slate-400">Sampling live stats...</div>
              )}
            </div>
          )}

          {inspectId && inspectMode === 'inspect' && (
            <div className="seaport-card space-y-2 p-4 text-xs">
              <div className="flex items-center justify-between">
                <span className="font-semibold text-slate-100">Container Inspect ({inspectId.slice(0, 12)})</span>
                <button
                  type="button"
                  onClick={async () => {
                    const ok = await copyToClipboard(inspectJSON);
                    if (ok) {
                      setCopiedInspect(true);
                      setTimeout(() => setCopiedInspect(false), 1800);
                    }
                  }}
                  className="seaport-btn-secondary py-1 text-[11px]"
                >
                  {copiedInspect ? <Check className="h-3 w-3 text-emerald-400" /> : <Copy className="h-3 w-3" />}
                  {copiedInspect ? 'Copied' : 'Copy JSON'}
                </button>
              </div>
              <pre className="max-h-80 overflow-auto rounded border border-slate-800 bg-slate-950 p-3 font-mono text-[11px] text-emerald-300">
                {inspectJSON || 'Loading inspect metadata...'}
              </pre>
            </div>
          )}

          {inspectId && inspectMode === 'logs' && (
            <div className="space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="text-xs text-slate-400">
                  Run deterministic failure signatures + optional redacted AI diagnostics on this container&apos;s logs.
                </span>
                <button
                  type="button"
                  onClick={diagnoseContainerLogs}
                  disabled={ctrDiagLoading}
                  className="seaport-btn-secondary py-1.5 text-xs text-cyan-300 disabled:opacity-50"
                >
                  <Sparkles className="h-3.5 w-3.5" /> {ctrDiagLoading ? 'Analyzing...' : 'Diagnose Logs'}
                </button>
              </div>
              {ctrDiagReport && (
                <div className="space-y-2 rounded-xl border border-cyan-500/30 bg-slate-950/90 p-3 text-xs">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <span className="font-semibold text-cyan-300">{ctrDiagReport.summary}</span>
                    <span className="rounded bg-slate-800 px-2 py-0.5 font-mono text-[10px] text-slate-300">engine: {ctrDiagReport.engine}</span>
                  </div>
                  {(ctrDiagReport.findings || []).length > 0 && (
                    <div className="space-y-1.5">
                      {ctrDiagReport.findings.map((f, idx) => (
                        <div key={idx} className="rounded border border-slate-800 bg-slate-900/70 p-2">
                          <div className="flex items-center gap-2 font-semibold">
                            <span className={`uppercase ${f.severity === 'critical' ? 'text-rose-400' : f.severity === 'warning' ? 'text-amber-300' : 'text-cyan-300'}`}>
                              [{f.severity}]
                            </span>
                            <span className="text-slate-100">{f.title}</span>
                          </div>
                          <div className="mt-0.5 text-slate-300">{f.detail}</div>
                          <div className="mt-1 font-mono text-[11px] text-emerald-300">Fix: {f.recommendation}</div>
                        </div>
                      ))}
                    </div>
                  )}
                  {ctrDiagReport.llm_analysis && (
                    <pre className="max-h-48 overflow-auto whitespace-pre-wrap rounded border border-indigo-500/30 bg-slate-900 p-2.5 font-sans text-xs text-slate-200">
                      {ctrDiagReport.llm_analysis}
                    </pre>
                  )}
                  {ctrDiagReport.llm_error && (
                    <div className="text-[11px] text-amber-300">LLM fallback note: {ctrDiagReport.llm_error}</div>
                  )}
                </div>
              )}
              {activeEndpoint?.portainer_conn_id || (epId && activeEndpoint?.connect_mode !== 'socket') ? (
                <pre className="max-h-72 overflow-auto rounded-xl border border-slate-800 bg-slate-950 p-3 font-mono text-xs text-emerald-300">
                  {portainerLogs || '(no logs returned)'}
                </pre>
              ) : (
                <VirtualizedLogViewer ssePath={`/api/v1/resources/containers/${encodeURIComponent(inspectId)}/logs${epQS}`} />
              )}
            </div>
          )}
          {inspectId && inspectMode === 'terminal' && (
            <Suspense fallback={<div className="rounded-lg border border-slate-800 bg-slate-950 p-6 text-xs text-slate-400">Loading Web Terminal...</div>}>
              <WebTerminal wsPath={`/api/v1/resources/containers/${encodeURIComponent(inspectId)}/terminal${epQS}`} />
            </Suspense>
          )}
          {inspectId && inspectMode === 'files' && archiveRes && (
            <div className="seaport-card p-4 text-xs">
              <div className="mb-3 flex flex-wrap items-center justify-between gap-2 font-mono text-slate-300">
                <div className="flex flex-wrap items-center gap-1">
                  <span>Archive Browser:</span>
                  <button
                    type="button"
                    onClick={() => browseFiles(inspectId, '/')}
                    className="rounded border border-slate-700 px-1.5 py-0.5 hover:bg-slate-800"
                  >
                    /
                  </button>
                  {archivePath !== '/' &&
                    archivePath
                      .split('/')
                      .filter(Boolean)
                      .map((seg, i, arr) => {
                        const target = '/' + arr.slice(0, i + 1).join('/');
                        return (
                          <button
                            key={target}
                            type="button"
                            onClick={() => browseFiles(inspectId, target)}
                            className="rounded border border-slate-700 px-1.5 py-0.5 hover:bg-slate-800"
                          >
                            {seg}
                          </button>
                        );
                      })}
                </div>
                {archivePath !== '/' && (
                  <button
                    type="button"
                    onClick={() => browseFiles(inspectId, parentArchivePath(archivePath))}
                    className="seaport-btn-secondary py-1 text-[11px]"
                  >
                    .. (Up)
                  </button>
                )}
              </div>
              <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                {(archiveRes.entries || []).slice(0, 60).map((e, idx) => (
                  <button
                    key={idx}
                    type="button"
                    onClick={() => browseFiles(inspectId, resolveArchiveEntryPath(archivePath, e.path))}
                    className="flex justify-between rounded border border-slate-800 bg-slate-950 px-3 py-1.5 text-left hover:bg-slate-800"
                  >
                    <span>{e.is_dir ? '📁 ' : '📄 '}{e.name}</span>
                    <span className="text-slate-500">{e.size} B</span>
                  </button>
                ))}
              </div>
              {archiveRes.content && (
                <pre className="mt-3 max-h-60 overflow-auto rounded border border-slate-800 bg-slate-950 p-3 font-mono text-emerald-300">
                  {archiveRes.content}
                </pre>
              )}
              <form onSubmit={writeContainerFile} className="mt-4 space-y-2 border-t border-slate-800 pt-3">
                <div className="text-xs font-semibold text-slate-300">Upload / Write File into {archivePath}</div>
                <div className="flex flex-wrap gap-2">
                  <input
                    className="seaport-input max-w-xs"
                    placeholder="filename (e.g. nginx.conf)"
                    required
                    value={uploadName}
                    onChange={(e) => setUploadName(e.target.value)}
                  />
                  <button type="submit" className="seaport-btn-primary text-xs">Write to Container</button>
                </div>
                <textarea
                  className="seaport-input h-24 w-full font-mono text-xs"
                  placeholder="File content..."
                  value={uploadContent}
                  onChange={(e) => setUploadContent(e.target.value)}
                />
              </form>
            </div>
          )}
        </div>
      )}

      {tab === 'images' && (
        <div className="seaport-card space-y-3 p-4 text-xs">
          <form onSubmit={pullImage} className="flex flex-wrap items-center gap-2">
            <input
              className="seaport-input max-w-sm"
              placeholder="nginx:1.27-alpine"
              required
              value={pullTag}
              onChange={(e) => setPullTag(e.target.value)}
            />
            <button type="submit" className="seaport-btn-primary">
              <Download className="h-3.5 w-3.5" /> Pull Image
            </button>
          </form>
          {scanResult && (
            <div className="rounded-lg border border-cyan-500/30 bg-cyan-500/10 p-3 text-cyan-200">
              <strong>{scanResult.image}</strong> ({scanResult.scanner}): {scanResult.summary}
            </div>
          )}
          {imgQ.isLoading ? (
            <TableRowsSkeleton rows={4} cols={3} />
          ) : (
            visibleImages.map((img) => {
              const tag = img.repo_tags?.[0] || img.id.slice(0, 19);
              return (
                <div key={img.id} className="flex items-center justify-between gap-2 rounded-lg border border-slate-800 bg-slate-950/60 p-3">
                  <div>
                    <div className="font-mono font-semibold text-slate-200">{tag}</div>
                    <div className="tabular-nums text-slate-400">{(img.size / (1024 * 1024)).toFixed(1)} MB</div>
                  </div>
                  <div className="flex items-center gap-2">
                    <button type="button" onClick={() => void scanImg(tag)} className="seaport-btn-secondary">
                      <ShieldAlert className="h-3.5 w-3.5" /> CVE Scan
                    </button>
                    <button type="button" onClick={() => void removeImage(img.id, tag)} className="seaport-btn-danger" title="Remove image">
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  </div>
                </div>
              );
            })
          )}
        </div>
      )}

      {tab === 'volumes' && (
        <div className="seaport-card space-y-3 p-4 text-xs">
          <form onSubmit={createVolume} className="flex flex-wrap items-center gap-2">
            <input
              className="seaport-input max-w-xs"
              placeholder="volume-name"
              required
              value={volName}
              onChange={(e) => setVolName(e.target.value)}
            />
            <input
              className="seaport-input w-32"
              placeholder="local"
              value={volDriver}
              onChange={(e) => setVolDriver(e.target.value)}
            />
            <button type="submit" className="seaport-btn-primary">
              <Plus className="h-3.5 w-3.5" /> Create Volume
            </button>
          </form>
          {volQ.isLoading ? (
            <TableRowsSkeleton rows={4} cols={2} />
          ) : (
            visibleVolumes.map((v) => (
              <div key={v.name} className="flex items-center justify-between rounded-lg border border-slate-800 bg-slate-950/60 p-3">
                <div>
                  <div className="font-semibold text-slate-200">{v.name} ({v.driver})</div>
                  <div className="font-mono text-[11px] text-slate-400">{v.mountpoint}</div>
                </div>
                <button
                  type="button"
                  onClick={() => void removeVolume(v.name)}
                  className="seaport-btn-danger"
                  title="Remove volume"
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              </div>
            ))
          )}
        </div>
      )}

      {tab === 'networks' && (
        <div className="seaport-card space-y-4 p-4 text-xs">
          <form onSubmit={createNetwork} className="flex flex-wrap items-center gap-3">
            <input className="seaport-input max-w-xs" placeholder="network-name" required value={netName} onChange={(e) => setNetName(e.target.value)} />
            <label className="flex items-center gap-2 text-slate-300">
              <input type="checkbox" checked={netInternal} onChange={(e) => setNetInternal(e.target.checked)} />
              internal: true (Zero internet egress)
            </label>
            <button type="submit" className="seaport-btn-primary">{t.resources.createInternalNet}</button>
          </form>
          {netQ.isLoading ? (
            <TableRowsSkeleton rows={4} cols={2} />
          ) : (
            <div className="space-y-2">
              {visibleNetworks.map((n) => (
                <div key={n.id} className="flex items-center justify-between rounded-lg border border-slate-800 bg-slate-950/60 p-3">
                  <div>
                    <span className="font-semibold text-slate-200">{n.name}</span>
                    <span className="ml-2 text-slate-400">driver: {n.driver}</span>
                    {n.internal && <span className="ml-2 rounded bg-indigo-500/20 px-2 py-0.5 text-indigo-300">internal: true</span>}
                  </div>
                  <button
                    type="button"
                    onClick={() => void removeNetwork(n.id, n.name)}
                    className="seaport-btn-danger"
                    title="Remove network"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {tab === 'events' && (
        <div className="seaport-card space-y-3 p-4">
          <div className="flex items-center justify-between">
            <div className="text-sm font-semibold">Recent Docker Engine Events (Last 60m)</div>
            <button type="button" onClick={() => void eventsQ.refetch()} className="seaport-btn-secondary py-1 text-xs">
              <RotateCw className="h-3.5 w-3.5" /> Refresh Events
            </button>
          </div>
          {eventsQ.isLoading ? (
            <TableRowsSkeleton rows={5} cols={5} />
          ) : (
            <div className="overflow-x-auto">
              <table className="w-full text-left text-xs">
                <thead className="border-b border-slate-800 text-slate-400">
                  <tr>
                    <th className="py-2">Time</th>
                    <th>Type</th>
                    <th>Action</th>
                    <th>Actor</th>
                    <th>Scope</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-800/70">
                  {visibleEvents.map((ev, idx) => (
                    <tr key={`${ev.time}-${ev.actor_id}-${idx}`}>
                      <td className="py-2 font-mono tabular-nums text-slate-400">{ev.time ? new Date(ev.time * 1000).toLocaleString() : '-'}</td>
                      <td className="font-semibold text-cyan-300">{ev.type}</td>
                      <td>{ev.action}</td>
                      <td className="font-mono text-slate-200">{ev.actor_name || ev.actor_id?.slice(0, 12) || '-'}</td>
                      <td className="text-slate-400">{ev.scope || 'local'}</td>
                    </tr>
                  ))}
                  {visibleEvents.length === 0 && (
                    <tr>
                      <td colSpan={5} className="py-4 text-center text-slate-400">No engine events recorded in the last 60 minutes.</td>
                    </tr>
                  )}
                </tbody>
              </table>
            </div>
          )}
        </div>
      )}

      {tab === 'audit' && (
        <div className="space-y-4">
          <div className="seaport-card space-y-3 p-4">
            <div className="flex items-center justify-between">
              <div className="text-sm font-semibold">Docker Host Summary</div>
              <button type="button" onClick={() => void hostAuditQ.refetch()} className="seaport-btn-secondary py-1 text-xs">
                <RotateCw className="h-3.5 w-3.5" /> Re-Audit Host
              </button>
            </div>
            <div className="grid grid-cols-1 gap-3 text-xs sm:grid-cols-3">
              {Object.entries(hostAuditQ.data?.host || { hostname: '-', os: '-', arch: '-' }).map(([field, val]) => (
                <div key={field} className="rounded border border-slate-800 bg-slate-950/70 p-2.5">
                  <div className="text-[10px] uppercase text-slate-500">{field}</div>
                  <div className="mt-1 truncate font-mono text-slate-200">{String(val ?? '-')}</div>
                </div>
              ))}
            </div>
          </div>

          <div className="seaport-card p-4">
            <div className="mb-3 text-sm font-semibold">Container Log-Driver & Rotation Audit (Disk Exhaustion Guard)</div>
            <div className="overflow-x-auto">
              <table className="w-full text-left text-xs">
                <thead className="border-b border-slate-800 text-slate-400">
                  <tr>
                    <th className="py-2">Container</th>
                    <th>Driver</th>
                    <th>Max Size</th>
                    <th>Health</th>
                    <th>Recommendation</th>
                  </tr>
                </thead>
                <tbody className="divide-y divide-slate-800/70">
                  {(hostAuditQ.data?.log_drivers || []).map((row) => (
                    <tr key={row.container_id}>
                      <td className="py-2 font-mono text-cyan-300">
                        {/^[a-f0-9]{64}$/i.test(row.container_id) ? row.container_id.slice(0, 12) : row.container_id}
                      </td>
                      <td className="font-mono">{row.driver || '-'}</td>
                      <td className="font-mono">{row.max_size || 'unbounded'}</td>
                      <td>
                        <span className={`rounded px-2 py-0.5 text-[10px] font-semibold ${row.healthy ? 'bg-emerald-500/20 text-emerald-300' : 'bg-rose-500/20 text-rose-300'}`}>
                          {row.healthy ? 'Healthy' : 'At Risk'}
                        </span>
                      </td>
                      <td className="text-slate-300">{row.recommendation || '-'}</td>
                    </tr>
                  ))}
                  {(hostAuditQ.data?.log_drivers || []).length === 0 && (
                    <tr>
                      <td colSpan={5} className="py-4 text-center text-slate-500">No containers audited on this endpoint.</td>
                    </tr>
                  )}
                </tbody>
              </table>
            </div>
          </div>
        </div>
      )}
        </>
      )}
    </div>
  );
}
