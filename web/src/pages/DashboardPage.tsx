import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Activity, Box, Layers, RefreshCw, Server } from 'lucide-react';
import { apiFetch, type NodeItem, type StackItem } from '../api/client';
import { useI18n } from '../i18n';

interface Props {
  envId: string;
  projectSlug: string;
  onSelectStack: (id: string) => void;
}

export function DashboardPage({ envId, projectSlug, onSelectStack }: Props) {
  const { t } = useI18n();
  const [discoverData, setDiscoverData] = useState<{
    disk_stacks: Array<{ project_slug: string; stack_name: string; disk_path: string; compose_filename: string }>;
    cli_stacks: Array<{ name: string; disk_path: string; status: string }>;
  } | null>(null);
  const [msg, setMsg] = useState('');

  const stacksQ = useQuery({ queryKey: ['stacks'], queryFn: () => apiFetch<StackItem[]>('/api/v1/stacks') });
  const nodesQ = useQuery({ queryKey: ['nodes'], queryFn: () => apiFetch<NodeItem[]>('/api/v1/nodes') });
  const ctrQ = useQuery({ queryKey: ['containers'], queryFn: () => apiFetch<{ items: unknown[] }>('/api/v1/resources/containers') });
  const jobsQ = useQuery({ queryKey: ['jobs'], queryFn: () => apiFetch<Array<{ id: string; job_type: string; state: string; server_partition: string }>>('/api/v1/jobs') });

  async function runScan() {
    const res = await apiFetch<typeof discoverData>('/api/v1/stacks/discover');
    setDiscoverData(res);
  }

  async function adoptStack(name: string, diskPath: string, proj = projectSlug || 'default') {
    const slug = name.toLowerCase().replace(/[^a-z0-9_-]/g, '-');
    const st = await apiFetch<StackItem>('/api/v1/stacks/adopt-cli', {
      method: 'POST',
      body: JSON.stringify({
        env_id: envId,
        node_id: 'local-node',
        project_slug: proj,
        name: slug,
        disk_path: diskPath,
      }),
    });
    setMsg(`Adopted ${st.name} as File-First stack.`);
    void stacksQ.refetch();
    onSelectStack(st.id);
  }

  const onlineNodes = (nodesQ.data || []).filter((n) => n.status === 'online').length;

  return (
    <div className="space-y-6">
      <div className="flex items-center justify-between">
        <h2 className="text-xl font-bold">{t.dashboard.title}</h2>
      </div>

      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-4">
        <StatCard icon={<Layers className="h-5 w-5 text-cyan-400" />} label={t.dashboard.stacksCount} value={String(stacksQ.data?.length ?? 0)} />
        <StatCard icon={<Server className="h-5 w-5 text-emerald-400" />} label={t.dashboard.nodesOnline} value={`${onlineNodes} / ${nodesQ.data?.length ?? 0}`} />
        <StatCard icon={<Box className="h-5 w-5 text-indigo-400" />} label={t.dashboard.containersCount} value={String(ctrQ.data?.items?.length ?? 0)} />
        <StatCard icon={<Activity className="h-5 w-5 text-amber-400" />} label={t.dashboard.queuedJobs} value={String(jobsQ.data?.length ?? 0)} />
      </div>

      <div className="seaport-card p-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h3 className="font-semibold text-slate-100">{t.dashboard.cliDiscovery}</h3>
            <p className="text-xs text-slate-400">{t.dashboard.cliDiscoveryDesc}</p>
          </div>
          <button type="button" onClick={runScan} className="seaport-btn-secondary">
            <RefreshCw className="h-4 w-4" /> {t.dashboard.scanBtn}
          </button>
        </div>
        {msg && <div className="mt-3 rounded-lg bg-emerald-500/15 px-3 py-2 text-xs text-emerald-300">{msg}</div>}
        {discoverData && (
          <div className="mt-4 grid grid-cols-1 gap-4 md:grid-cols-2">
            <div>
              <div className="mb-2 text-xs font-semibold uppercase text-slate-400">Disk Stacks (/opt/stacks)</div>
              {(discoverData.disk_stacks || []).length === 0 ? (
                <div className="text-xs text-slate-500">No unmanaged stacks found on disk.</div>
              ) : (
                <div className="space-y-2">
                  {discoverData.disk_stacks.map((ds) => (
                    <div key={ds.disk_path} className="flex items-center justify-between rounded-lg border border-slate-800 bg-slate-950/70 p-2.5 text-xs">
                      <div>
                        <div className="font-medium text-slate-200">{ds.project_slug}/{ds.stack_name}</div>
                        <div className="font-mono text-[11px] text-slate-500">{ds.disk_path}</div>
                      </div>
                      <button type="button" onClick={() => adoptStack(ds.stack_name, ds.disk_path, ds.project_slug)} className="seaport-btn-primary px-2.5 py-1 text-xs">
                        {t.dashboard.adoptBtn}
                      </button>
                    </div>
                  ))}
                </div>
              )}
            </div>
            <div>
              <div className="mb-2 text-xs font-semibold uppercase text-slate-400">Running Docker CLI Stacks (com.docker.compose.project)</div>
              {(discoverData.cli_stacks || []).length === 0 ? (
                <div className="text-xs text-slate-500">No external CLI Compose stacks detected.</div>
              ) : (
                <div className="space-y-2">
                  {discoverData.cli_stacks.map((cs) => (
                    <div key={cs.name} className="flex items-center justify-between rounded-lg border border-slate-800 bg-slate-950/70 p-2.5 text-xs">
                      <div>
                        <div className="font-medium text-slate-200">{cs.name} ({cs.status})</div>
                        <div className="font-mono text-[11px] text-slate-500">{cs.disk_path || 'unknown working_dir'}</div>
                      </div>
                      <button type="button" onClick={() => adoptStack(cs.name, cs.disk_path)} className="seaport-btn-primary px-2.5 py-1 text-xs">
                        {t.dashboard.adoptBtn}
                      </button>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </div>
        )}
      </div>

      <div className="seaport-card p-5">
        <h3 className="mb-3 font-semibold">{t.dashboard.queuedJobs}</h3>
        <div className="space-y-2">
          {(jobsQ.data || []).slice(0, 8).map((j) => (
            <div key={j.id} className="flex items-center justify-between rounded-lg border border-slate-800/80 bg-slate-950/60 px-3 py-2 text-xs">
              <span className="font-mono text-slate-200">{j.job_type}</span>
              <span className="text-slate-400">node: {j.server_partition}</span>
              <span className="rounded-full bg-slate-800 px-2 py-0.5 font-medium text-cyan-300">{j.state}</span>
            </div>
          ))}
          {(jobsQ.data || []).length === 0 && <div className="text-xs text-slate-500">No jobs recorded yet.</div>}
        </div>
      </div>
    </div>
  );
}

function StatCard({ icon, label, value }: { icon: React.ReactNode; label: string; value: string }) {
  return (
    <div className="seaport-card flex items-center gap-4 p-4">
      <div className="flex h-11 w-11 items-center justify-center rounded-xl bg-slate-800/90">{icon}</div>
      <div>
        <div className="text-xs text-slate-400">{label}</div>
        <div className="text-2xl font-bold text-slate-100">{value}</div>
      </div>
    </div>
  );
}
