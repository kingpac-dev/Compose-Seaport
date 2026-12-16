import { useState } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { Activity, ArrowRight, Box, CheckCircle2, Cpu, HardDrive, Layers, Network, Package, Radio, RefreshCw, Server } from 'lucide-react';
import {
  apiFetch,
  type DiscoveredStack,
  type EndpointItem,
  type NodeItem,
  type StackItem,
} from '../api/client';
import { StatCardsSkeleton } from '../components/Skeleton';
import { useToast } from '../components/ToastProvider';
import { useI18n } from '../i18n';

interface Props {
  orgId: string;
  envId: string;
  projectSlug: string;
  activeEndpoint?: EndpointItem | null;
  onSelectStack: (id: string) => void;
  onNavigate?: (page: string) => void;
}

interface DiscoverResponse {
  disk_stacks: Array<{ project_slug: string; stack_name: string; disk_path: string; compose_filename: string }>;
  cli_stacks: Array<{ name: string; disk_path: string; status: string }>;
  discovered_stacks?: DiscoveredStack[];
}

export function DashboardPage({ orgId, envId, projectSlug, activeEndpoint = null, onSelectStack, onNavigate }: Props) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();
  const [adoptingAll, setAdoptingAll] = useState(false);
  const [pingingAll, setPingingAll] = useState(false);
  const [fleetDrift, setFleetDrift] = useState<{
    total: number;
    in_sync: number;
    drifted: number;
    unreachable: number;
    items: Array<{
      stack_id: string;
      stack_name: string;
      project_slug: string;
      node_id: string;
      reachable: boolean;
      drifted: boolean;
      compose_drifted: boolean;
      env_drifted: boolean;
      latest_revision_num: number;
      error?: string;
    }>;
  } | null>(null);
  const [scanningDrift, setScanningDrift] = useState(false);

  const epId = activeEndpoint?.id || '';
  const epQS = epId ? `?endpoint_id=${encodeURIComponent(epId)}` : '';
  const orgQS = orgId ? `?org_id=${encodeURIComponent(orgId)}` : '';
  const discoverQS = new URLSearchParams();
  if (orgId) discoverQS.set('org_id', orgId);
  if (epId) discoverQS.set('endpoint_id', epId);
  const isK8s = activeEndpoint?.env_type === 'kubernetes';

  const stacksQ = useQuery({
    queryKey: ['stacks', orgId],
    queryFn: () => apiFetch<StackItem[]>(`/api/v1/stacks${orgQS}`),
  });
  const nodesQ = useQuery({
    queryKey: ['nodes', orgId],
    queryFn: () => apiFetch<NodeItem[]>(`/api/v1/nodes${orgQS}`),
  });
  const discoverQ = useQuery({
    queryKey: ['stacks_discover', orgId, epId],
    queryFn: () => apiFetch<DiscoverResponse>(`/api/v1/stacks/discover?${discoverQS.toString()}`),
    enabled: !isK8s,
  });
  const ctrQ = useQuery({
    queryKey: ['containers', epId],
    queryFn: () => apiFetch<{ items: Array<{ state: string }> }>(`/api/v1/resources/containers${epQS}`),
    enabled: !isK8s,
  });
  const imgQ = useQuery({
    queryKey: ['images', epId],
    queryFn: () => apiFetch<{ items: unknown[] }>(`/api/v1/resources/images${epQS}`),
    enabled: !isK8s,
  });
  const volQ = useQuery({
    queryKey: ['volumes', epId],
    queryFn: () => apiFetch<{ items: unknown[] }>(`/api/v1/resources/volumes${epQS}`),
    enabled: !isK8s,
  });
  const netQ = useQuery({
    queryKey: ['networks', epId],
    queryFn: () => apiFetch<{ items: unknown[] }>(`/api/v1/resources/networks${epQS}`),
    enabled: !isK8s,
  });
  const k8sNsQ = useQuery({
    queryKey: ['k8s_namespaces', epId],
    queryFn: () =>
      apiFetch<{ items: Array<{ name: string; status: string; created_at?: string }>; k8s_error?: string }>(
        `/api/v1/endpoints/${encodeURIComponent(epId)}/k8s/namespaces`
      ),
    enabled: isK8s && !!epId,
  });
  const jobsQ = useQuery({
    queryKey: ['jobs', orgId],
    queryFn: () => apiFetch<Array<{ id: string; job_type: string; state: string; server_partition: string }>>(`/api/v1/jobs${orgQS}`),
  });

  async function scanFleetDrift() {
    setScanningDrift(true);
    try {
      const summary = await apiFetch<NonNullable<typeof fleetDrift>>(`/api/v1/stacks/drift-summary${orgQS}`);
      setFleetDrift(summary);
      toast.info(`Drift scan complete: ${summary.in_sync}/${summary.total} in sync.`);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to scan fleet drift');
    } finally {
      setScanningDrift(false);
    }
  }

  async function pingAllEndpoints() {
    setPingingAll(true);
    try {
      const res = await apiFetch<{ total: number; online: number; offline: number }>(
        `/api/v1/endpoints/ping-all${orgQS}`,
        { method: 'POST' }
      );
      toast.success(`Pinged ${res.total} endpoints: ${res.online} online, ${res.offline} offline.`);
      void qc.invalidateQueries({ queryKey: ['endpoints'] });
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to ping endpoints');
    } finally {
      setPingingAll(false);
    }
  }

  async function adoptStack(ds: DiscoveredStack, overrideProject = '') {
    try {
      const st = await apiFetch<StackItem>('/api/v1/stacks/adopt-cli', {
        method: 'POST',
        body: JSON.stringify({
          env_id: envId,
          node_id: activeEndpoint?.node_id || 'local-node',
          endpoint_id: epId,
          project_slug: overrideProject || projectSlug || 'default',
          name: ds.name,
          disk_path: ds.disk_path || '',
          config_files: ds.config_files || '',
          portainer_conn_id: ds.portainer_conn_id || '',
          portainer_stack_id: ds.portainer_stack_id || 0,
        }),
      });
      toast.success(`Adopted "${ds.name}" into File-First (/opt/stacks/${st.project_slug}/${st.name}) without stopping containers.`);
      void stacksQ.refetch();
      void discoverQ.refetch();
      onSelectStack(st.id);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : `Failed to adopt "${ds.name}"`);
    }
  }

  async function adoptDiskStack(name: string, diskPath: string, proj: string) {
    try {
      const st = await apiFetch<StackItem>('/api/v1/stacks/adopt-cli', {
        method: 'POST',
        body: JSON.stringify({
          env_id: envId,
          node_id: activeEndpoint?.node_id || 'local-node',
          endpoint_id: epId,
          project_slug: proj || projectSlug || 'default',
          name,
          disk_path: diskPath,
        }),
      });
      toast.success(`Adopted disk stack "${st.name}" as File-First.`);
      void stacksQ.refetch();
      void discoverQ.refetch();
      onSelectStack(st.id);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : `Failed to adopt "${name}"`);
    }
  }

  async function adoptAllExternal() {
    setAdoptingAll(true);
    try {
      const res = await apiFetch<{ adopted: number }>('/api/v1/stacks/adopt-all', {
        method: 'POST',
        body: JSON.stringify({
          org_id: orgId,
          env_id: envId,
          endpoint_id: epId,
          project_slug: projectSlug || 'default',
        }),
      });
      toast.success(`Adopted ${res.adopted} external stack(s) into File-First (/opt/stacks) without stopping running containers.`);
      void stacksQ.refetch();
      void discoverQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to adopt external stacks');
    } finally {
      setAdoptingAll(false);
    }
  }

  const managedStacks = stacksQ.data || [];
  const discoveredStacks = discoverQ.data?.discovered_stacks || [];
  const unmanagedStacks = discoveredStacks.filter((d) => !d.managed);
  const totalStacks = managedStacks.length + unmanagedStacks.length;

  const containers = ctrQ.data?.items || [];
  const runningCtrs = containers.filter((c) => c.state === 'running').length;
  const stoppedCtrs = containers.length - runningCtrs;
  const containerHealthPct = containers.length > 0 ? Math.round((runningCtrs / containers.length) * 100) : 100;
  const onlineNodes = (nodesQ.data || []).filter((n) => n.status === 'online').length;

  return (
    <div className="space-y-6">
      {/* Control Plane Command Strip */}
      <div className="seaport-card seaport-grid-bg flex flex-wrap items-center justify-between gap-4 p-5">
        <div className="space-y-1">
          <div className="flex flex-wrap items-center gap-2.5">
            <h2 className="text-xl font-bold tracking-tight text-slate-50">{t.dashboard.title}</h2>
            {activeEndpoint && (
              <span className={activeEndpoint.status === 'online' ? 'seaport-badge-ok' : 'seaport-badge-warn'}>
                {activeEndpoint.status === 'online' && <span className="seaport-pulse-dot" />}
                {activeEndpoint.name}
              </span>
            )}
          </div>
          {activeEndpoint ? (
            <div className="font-mono text-xs text-slate-400">
              {activeEndpoint.env_type} • <span className="text-cyan-300">{activeEndpoint.url}</span>
            </div>
          ) : (
            <div className="text-xs text-slate-400">Select an active Environment in the sidebar to inspect live runtime telemetry.</div>
          )}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {onNavigate && (
            <>
              <button type="button" onClick={() => onNavigate('architecture')} className="seaport-btn-secondary py-1.5 text-xs">
                <Cpu className="h-3.5 w-3.5 text-cyan-400" /> Architecture
              </button>
              <button type="button" onClick={() => onNavigate('stacks')} className="seaport-btn-primary py-1.5 text-xs">
                Web IDE <ArrowRight className="h-3.5 w-3.5" />
              </button>
            </>
          )}
          <button
            type="button"
            disabled={pingingAll}
            onClick={() => void pingAllEndpoints()}
            className="seaport-btn-secondary py-1.5 text-xs disabled:opacity-50"
          >
            <Radio className={`h-3.5 w-3.5 text-emerald-400 ${pingingAll ? 'animate-pulse' : ''}`} /> Ping All
          </button>
          <button
            type="button"
            onClick={() => {
              void stacksQ.refetch();
              void nodesQ.refetch();
              void jobsQ.refetch();
              if (isK8s) {
                void k8sNsQ.refetch();
              } else {
                void discoverQ.refetch();
                void ctrQ.refetch();
                void imgQ.refetch();
                void volQ.refetch();
                void netQ.refetch();
              }
            }}
            className="seaport-btn-secondary py-1.5 text-xs"
          >
            <RefreshCw className={`h-3.5 w-3.5 ${stacksQ.isFetching || discoverQ.isFetching || ctrQ.isFetching ? 'animate-spin' : ''}`} /> {t.dashboard.scanBtn}
          </button>
        </div>
      </div>

      {isK8s ? (
        <div className="space-y-4">
          {k8sNsQ.isLoading ? (
            <StatCardsSkeleton count={4} />
          ) : (
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
              <StatCard
                icon={<Network className="h-5 w-5 text-sky-400" />}
                label="Kubernetes Cluster"
                value={activeEndpoint?.status || 'online'}
                sub={activeEndpoint?.url}
                onClick={() => onNavigate?.('endpoints')}
              />
              <StatCard
                icon={<Layers className="h-5 w-5 text-cyan-400" />}
                label="Namespaces"
                value={String(k8sNsQ.data?.items?.length ?? 0)}
                sub={activeEndpoint?.name}
                onClick={() => onNavigate?.('resources')}
              />
              <StatCard
                icon={<Server className="h-5 w-5 text-emerald-400" />}
                label={t.dashboard.nodesOnline}
                value={`${onlineNodes} / ${nodesQ.data?.length ?? 0}`}
                sub={`Control Plane Nodes`}
                onClick={() => onNavigate?.('nodes')}
              />
              <StatCard
                icon={<Activity className="h-5 w-5 text-amber-400" />}
                label="Jobs"
                value={String(jobsQ.data?.length ?? 0)}
                onClick={() => onNavigate?.('projects')}
              />
            </div>
          )}
          <div className="seaport-card space-y-3 p-5 text-xs">
            <div className="font-semibold text-slate-100">Kubernetes Namespaces ({activeEndpoint?.name})</div>
            {k8sNsQ.data?.k8s_error && (
              <div className="rounded border border-amber-500/30 bg-amber-500/10 p-2.5 text-amber-200">
                {k8sNsQ.data.k8s_error}
              </div>
            )}
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
              {(k8sNsQ.data?.items || []).map((ns) => (
                <div key={ns.name} className="flex items-center justify-between rounded-lg border border-slate-800 bg-slate-950/70 px-3 py-2">
                  <span className="font-mono font-semibold text-slate-200">{ns.name}</span>
                  <span className="rounded bg-emerald-500/15 px-2 py-0.5 text-emerald-300">{ns.status}</span>
                </div>
              ))}
            </div>
          </div>
        </div>
      ) : (
        <>
          {stacksQ.isLoading || ctrQ.isLoading ? (
            <StatCardsSkeleton count={6} />
          ) : (
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-6">
              <StatCard
                icon={<Layers className="h-5 w-5 text-cyan-400" />}
                label={t.dashboard.stacksCount}
                value={String(totalStacks)}
                sub={`${managedStacks.length} File-First • ${unmanagedStacks.length} External`}
                onClick={() => onNavigate?.('stacks')}
              />
              <StatCard
                icon={<Box className="h-5 w-5 text-indigo-400" />}
                label={t.dashboard.containersCount}
                value={String(containers.length)}
                sub={`${runningCtrs} running • ${stoppedCtrs} stopped`}
                progressPct={containers.length > 0 ? containerHealthPct : undefined}
                onClick={() => onNavigate?.('resources')}
              />
              <StatCard
                icon={<Package className="h-5 w-5 text-sky-400" />}
                label={t.dashboard.imagesCount}
                value={String(imgQ.data?.items?.length ?? 0)}
                onClick={() => onNavigate?.('resources')}
              />
              <StatCard
                icon={<HardDrive className="h-5 w-5 text-purple-400" />}
                label={t.dashboard.volumesCount}
                value={String(volQ.data?.items?.length ?? 0)}
                onClick={() => onNavigate?.('resources')}
              />
              <StatCard
                icon={<Network className="h-5 w-5 text-teal-400" />}
                label={t.dashboard.networksCount}
                value={String(netQ.data?.items?.length ?? 0)}
                onClick={() => onNavigate?.('resources')}
              />
              <StatCard
                icon={<Server className="h-5 w-5 text-emerald-400" />}
                label={t.dashboard.nodesOnline}
                value={`${onlineNodes} / ${nodesQ.data?.length ?? 0}`}
                sub={`Jobs: ${jobsQ.data?.length ?? 0}`}
                onClick={() => onNavigate?.('nodes')}
              />
            </div>
          )}

          <div className="seaport-card p-5">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div>
                <h3 className="font-semibold text-slate-100">{t.dashboard.cliDiscovery}</h3>
                <p className="text-xs text-slate-400">{t.dashboard.cliDiscoveryDesc}</p>
              </div>
              <div className="flex items-center gap-2">
                {unmanagedStacks.length > 0 && (
                  <button
                    type="button"
                    disabled={adoptingAll}
                    onClick={adoptAllExternal}
                    className="seaport-btn-primary py-1.5 text-xs"
                  >
                    {t.dashboard.adoptAllBtn} ({unmanagedStacks.length})
                  </button>
                )}
                <button type="button" onClick={() => void discoverQ.refetch()} className="seaport-btn-secondary py-1.5 text-xs">
                  <RefreshCw className={`h-3.5 w-3.5 ${discoverQ.isFetching ? 'animate-spin' : ''}`} /> {t.dashboard.scanBtn}
                </button>
              </div>
            </div>

            <div className="mt-4 grid grid-cols-1 gap-4 lg:grid-cols-12">
              <div className="lg:col-span-8">
                <div className="mb-2 text-xs font-semibold uppercase text-slate-400">
                  Live Environment Compose / Swarm / Portainer Stacks ({discoveredStacks.length})
                </div>
                {discoveredStacks.length === 0 ? (
                  <div className="text-xs text-slate-400">No external CLI Compose stacks detected on this environment.</div>
                ) : (
                  <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                    {discoveredStacks.map((ds) => (
                      <div key={ds.name} className="flex items-center justify-between gap-2 rounded-lg border border-slate-800 bg-slate-950/70 p-2.5 text-xs">
                        <div className="min-w-0">
                          <div className="flex items-center gap-1.5 font-medium text-slate-200">
                            <span className="truncate">{ds.name}</span>
                            <span
                              className={`rounded px-1.5 py-0.5 text-[10px] ${
                                ds.status === 'running'
                                  ? 'bg-emerald-500/15 text-emerald-300'
                                  : ds.status === 'partial'
                                  ? 'bg-amber-500/15 text-amber-300'
                                  : 'bg-slate-800 text-slate-400'
                              }`}
                            >
                              {ds.status}
                            </span>
                          </div>
                          <div className="mt-0.5 truncate font-mono text-[10px] text-slate-400 tabular-nums">
                            {ds.running_count}/{ds.container_count} containers • {ds.source}
                            {ds.disk_path ? ` • ${ds.disk_path}` : ''}
                          </div>
                        </div>
                        {ds.managed ? (
                          <button
                            type="button"
                            onClick={() => ds.managed_stack_id && onSelectStack(ds.managed_stack_id)}
                            className="flex shrink-0 items-center gap-1 rounded border border-emerald-500/40 bg-emerald-500/10 px-2 py-1 text-[11px] text-emerald-300 hover:bg-emerald-500/20"
                          >
                            <CheckCircle2 className="h-3 w-3" /> Managed
                          </button>
                        ) : (
                          <button
                            type="button"
                            onClick={() => adoptStack(ds)}
                            className="seaport-btn-primary shrink-0 px-2.5 py-1 text-xs"
                          >
                            {t.dashboard.adoptBtn}
                          </button>
                        )}
                      </div>
                    ))}
                  </div>
                )}
              </div>

              <div className="lg:col-span-4">
                <div className="mb-2 text-xs font-semibold uppercase text-slate-400">Disk Stacks (/opt/stacks)</div>
                {(discoverQ.data?.disk_stacks || []).length === 0 ? (
                  <div className="text-xs text-slate-400">No unmanaged stacks found on disk.</div>
                ) : (
                  <div className="space-y-2">
                    {(discoverQ.data?.disk_stacks || []).map((ds) => (
                      <div key={ds.disk_path} className="flex items-center justify-between rounded-lg border border-slate-800 bg-slate-950/70 p-2.5 text-xs">
                        <div className="min-w-0">
                          <div className="truncate font-medium text-slate-200">{ds.project_slug}/{ds.stack_name}</div>
                          <div className="truncate font-mono text-[10px] text-slate-400">{ds.disk_path}</div>
                        </div>
                        <button
                          type="button"
                          onClick={() => adoptDiskStack(ds.stack_name, ds.disk_path, ds.project_slug)}
                          className="seaport-btn-primary shrink-0 px-2.5 py-1 text-xs"
                        >
                          {t.dashboard.adoptBtn}
                        </button>
                      </div>
                    ))}
                  </div>
                )}
              </div>
            </div>
          </div>
        </>
      )}

      <div className="grid grid-cols-1 gap-6 xl:grid-cols-2">
        <div className="seaport-card space-y-3 p-5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <h3 className="flex items-center gap-2 font-semibold">
              <HardDrive className="h-4 w-4 text-cyan-400" />
              File-First Fleet Drift Health
            </h3>
            <button
              type="button"
              onClick={() => void scanFleetDrift()}
              disabled={scanningDrift}
              className="seaport-btn-secondary py-1 text-xs disabled:opacity-50"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${scanningDrift ? 'animate-spin' : ''}`} />
              {scanningDrift ? 'Scanning...' : 'Scan Fleet Drift'}
            </button>
          </div>
          {fleetDrift ? (
            <div className="space-y-3 text-xs">
              <div className="flex flex-wrap gap-2 tabular-nums">
                <span className="rounded-full border border-slate-800 bg-slate-950/70 px-2.5 py-0.5 text-[11px] text-slate-300">
                  Total: <strong>{fleetDrift.total}</strong>
                </span>
                <span className="seaport-badge-ok">
                  In Sync: <strong>{fleetDrift.in_sync}</strong>
                </span>
                <span className="seaport-badge-warn">
                  Drifted: <strong>{fleetDrift.drifted}</strong>
                </span>
                <span className="seaport-badge-err">
                  Unreachable: <strong>{fleetDrift.unreachable}</strong>
                </span>
              </div>
              {(fleetDrift.items || []).filter((it) => it.drifted || !it.reachable).length > 0 && (
                <div className="space-y-1.5">
                  {fleetDrift.items
                    .filter((it) => it.drifted || !it.reachable)
                    .map((it) => (
                      <button
                        key={it.stack_id}
                        type="button"
                        onClick={() => onSelectStack(it.stack_id)}
                        className="flex w-full items-center justify-between rounded-xl border border-amber-500/30 bg-slate-950/70 px-3 py-2 text-left transition hover:border-cyan-500/50"
                      >
                        <span className="font-mono text-slate-200">{it.project_slug}/{it.stack_name}</span>
                        <span className="text-[11px] text-amber-300">
                          {!it.reachable ? `unreachable (${it.error || 'offline'})` : `${it.compose_drifted ? 'compose ' : ''}${it.env_drifted ? '.env ' : ''}modified on host`}
                        </span>
                      </button>
                    ))}
                </div>
              )}
            </div>
          ) : (
            <div className="text-xs text-slate-400">Click "Scan Fleet Drift" to verify File-First disk manifests across all managed stacks.</div>
          )}
        </div>

        <div className="seaport-card p-5">
          <h3 className="mb-3 flex items-center gap-2 font-semibold">
            <Activity className="h-4 w-4 text-amber-400" />
            {t.dashboard.queuedJobs}
          </h3>
          <div className="space-y-2">
            {(jobsQ.data || []).slice(0, 8).map((j) => {
              const badgeCls =
                j.state === 'completed' || j.state === 'succeeded' || j.state === 'done'
                  ? 'seaport-badge-ok'
                  : j.state === 'failed' || j.state === 'error'
                    ? 'seaport-badge-err'
                    : j.state === 'running'
                      ? 'seaport-badge-warn'
                      : 'seaport-badge-info';
              return (
                <div key={j.id} className="flex items-center justify-between rounded-xl border border-slate-800/80 bg-slate-950/60 px-3 py-2 text-xs">
                  <span className="font-mono text-slate-200">{j.job_type}</span>
                  <span className="text-slate-400">node: {j.server_partition}</span>
                  <span className={`${badgeCls} tabular-nums`}>{j.state}</span>
                </div>
              );
            })}
            {(jobsQ.data || []).length === 0 && <div className="text-xs text-slate-400">No jobs recorded yet.</div>}
          </div>
        </div>
      </div>
    </div>
  );
}

function StatCard({
  icon,
  label,
  value,
  sub,
  progressPct,
  onClick,
}: {
  icon: React.ReactNode;
  label: string;
  value: string;
  sub?: string;
  progressPct?: number;
  onClick?: () => void;
}) {
  const Tag = onClick ? 'button' : 'div';
  return (
    <Tag
      {...(onClick ? { type: 'button' as const, onClick } : {})}
      className={`seaport-card flex flex-col justify-between gap-2.5 p-4 text-left ${onClick ? 'seaport-card-interactive focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-cyan-400/60' : ''}`}
    >
      <div className="flex items-center gap-3.5">
        <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl border border-slate-700/70 bg-slate-800/80">{icon}</div>
        <div className="min-w-0">
          <div className="truncate text-[11px] font-medium text-slate-400">{label}</div>
          <div className="text-2xl font-bold tracking-tight text-slate-100 tabular-nums">{value}</div>
          {sub && <div className="truncate text-[10px] text-slate-400">{sub}</div>}
        </div>
      </div>
      {progressPct !== undefined && (
        <div className="h-1 w-full overflow-hidden rounded-full bg-slate-800">
          <div
            className={`h-full transition-all ${progressPct >= 80 ? 'bg-emerald-400' : progressPct >= 50 ? 'bg-amber-400' : 'bg-rose-400'}`}
            style={{ width: `${Math.min(100, Math.max(0, progressPct))}%` }}
          />
        </div>
      )}
    </Tag>
  );
}
