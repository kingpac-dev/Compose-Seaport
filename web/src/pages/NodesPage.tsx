import { useEffect, useMemo, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Activity, Check, Copy, HardDrive, Plus, Search, Server, Trash2, X } from 'lucide-react';
import { apiFetch, type BackupRunItem, type FinOpsNodeReport, type FinOpsSummary, type NodeItem, type StackItem, type TelemetryHistoryPoint } from '../api/client';
import { copyToClipboard } from '../api/clipboard';
import { useConfirm } from '../components/ConfirmDialog';
import { StatCardsSkeleton, TableRowsSkeleton } from '../components/Skeleton';
import { useToast } from '../components/ToastProvider';
import { useI18n } from '../i18n';

function formatRelativeSeen(ts?: number): string {
  if (!ts) return 'never';
  const ms = ts < 1e12 ? ts * 1000 : ts;
  const diffSec = Math.max(0, Math.floor((Date.now() - ms) / 1000));
  if (diffSec < 60) return `${diffSec}s ago`;
  const min = Math.floor(diffSec / 60);
  if (min < 60) return `${min}m ago`;
  const hr = Math.floor(min / 60);
  if (hr < 24) return `${hr}h ago`;
  return `${Math.floor(hr / 24)}d ago`;
}

interface Props {
  orgId: string;
}

export function NodesPage({ orgId }: Props) {
  const { t } = useI18n();
  const toast = useToast();
  const confirm = useConfirm();
  const [nodeSearch, setNodeSearch] = useState('');
  const [roleFilter, setRoleFilter] = useState<'all' | 'runtime' | 'build' | 'control'>('all');
  const [statusFilter, setStatusFilter] = useState<'all' | 'online' | 'maintenance' | 'offline'>('all');
  const [nodeName, setNodeName] = useState('');
  const [nodeRole, setNodeRole] = useState<'runtime' | 'build' | 'hybrid'>('runtime');
  const [joinOutput, setJoinOutput] = useState<{ install_script: string; token: string } | null>(null);
  const [copiedScript, setCopiedScript] = useState(false);
  const [telemetry, setTelemetry] = useState<{
    node_id: string;
    memory_actual: number;
    shmem_ratio_pct: number;
    high_shmem_alert: boolean;
    cfs_throttle_pct: number;
    cfs_throttle_alert: boolean;
  } | null>(null);

  const [bStackId, setBStackId] = useState('');
  const [bBucket, setBBucket] = useState('seaport-backups');
  const [bEndpoint, setBEndpoint] = useState('https://s3.example.com');
  const [bDBType, setBDBType] = useState('postgres');
  const [bDBSvc, setBDBSvc] = useState('db');
  const [bAccessKey, setBAccessKey] = useState('');
  const [bSecretKey, setBSecretKey] = useState('');
  const [bRepoPassword, setBRepoPassword] = useState('');
  const [credsForId, setCredsForId] = useState('');
  const [cAccessKey, setCAccessKey] = useState('');
  const [cSecretKey, setCSecretKey] = useState('');
  const [cRepoPassword, setCRepoPassword] = useState('');
  const [bCron, setBCron] = useState('0 2 * * *');
  const [bRetention, setBRetention] = useState(14);
  const [runningBackupId, setRunningBackupId] = useState('');
  const [selectedHistoryNodeId, setSelectedHistoryNodeId] = useState('');
  const [copiedSnippetId, setCopiedSnippetId] = useState('');
  const [restorePlan, setRestorePlan] = useState<{
    run_id: string;
    stack_name: string;
    snapshot_id: string;
    restorable?: boolean;
    env_setup_cmd?: string;
    restic_restore_cmd: string;
    db_restore_cmd: string;
    verify_cmd: string;
    note: string;
  } | null>(null);
  const [copiedRestoreCmd, setCopiedRestoreCmd] = useState(false);

  const orgQS = orgId ? `?org_id=${encodeURIComponent(orgId)}` : '';

  useEffect(() => {
    setJoinOutput(null);
    setTelemetry(null);
    setBStackId('');
    setSelectedHistoryNodeId('');
    setRestorePlan(null);
  }, [orgId]);

  const nodesQ = useQuery({ queryKey: ['nodes', orgId], queryFn: () => apiFetch<NodeItem[]>(`/api/v1/nodes${orgQS}`) });
  const stacksQ = useQuery({ queryKey: ['stacks', orgId], queryFn: () => apiFetch<StackItem[]>(`/api/v1/stacks${orgQS}`) });
  const backupsQ = useQuery({
    queryKey: ['backups', orgId],
    queryFn: () => apiFetch<Array<{ id: string; stack_id: string; schedule_cron: string; s3_bucket: string; db_type: string; db_service?: string; retention_days?: number; has_s3_credentials?: boolean; has_restic_password?: boolean }>>(`/api/v1/backups/configs${orgQS}`),
  });
  const backupRunsQ = useQuery({
    queryKey: ['backup_runs', orgId],
    queryFn: () => apiFetch<BackupRunItem[]>(`/api/v1/backups/runs${orgQS}`),
  });
  const finopsQ = useQuery({
    queryKey: ['finops_recommendations', orgId],
    queryFn: () => apiFetch<FinOpsSummary>(`/api/v1/finops/recommendations${orgQS ? `${orgQS}&days=30` : '?days=30'}`),
    enabled: !!orgId,
  });
  const historyNodeId = selectedHistoryNodeId || nodesQ.data?.[0]?.id || '';
  const historyQ = useQuery({
    queryKey: ['telemetry_history', historyNodeId],
    queryFn: () =>
      apiFetch<{ node_id: string; days: number; items: TelemetryHistoryPoint[]; report: FinOpsNodeReport }>(
        `/api/v1/nodes/${encodeURIComponent(historyNodeId)}/telemetry/history?days=30`
      ),
    enabled: !!historyNodeId,
  });

  async function mintToken(e: React.FormEvent) {
    e.preventDefault();
    try {
      const res = await apiFetch<typeof joinOutput>('/api/v1/nodes/tokens', {
        method: 'POST',
        body: JSON.stringify({ org_id: orgId, node_name: nodeName, role: nodeRole }),
      });
      setJoinOutput(res);
      setCopiedScript(false);
      setNodeName('');
      toast.success('Generated mTLS node join script.');
      void nodesQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to generate node installer token');
    }
  }

  async function handleCopyScript() {
    if (!joinOutput?.install_script) return;
    const ok = await copyToClipboard(joinOutput.install_script);
    if (ok) {
      setCopiedScript(true);
      setTimeout(() => setCopiedScript(false), 2000);
    } else {
      toast.error('Clipboard copy failed — copy the script manually.');
    }
  }

  async function loadTelemetry(nodeId: string) {
    setSelectedHistoryNodeId(nodeId);
    try {
      const res = await apiFetch<typeof telemetry>(`/api/v1/nodes/${encodeURIComponent(nodeId)}/telemetry`);
      setTelemetry(res);
      void historyQ.refetch();
      void finopsQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to load node telemetry');
    }
  }

  async function copyComposeSnippet(nodeId: string, snippet: string) {
    const ok = await copyToClipboard(snippet);
    if (ok) {
      setCopiedSnippetId(nodeId);
      setTimeout(() => setCopiedSnippetId(''), 2000);
    } else {
      toast.error('Clipboard copy failed — copy the Compose snippet manually.');
    }
  }

  async function loadRestorePlan(runId: string) {
    try {
      const plan = await apiFetch<NonNullable<typeof restorePlan>>(`/api/v1/backups/runs/${encodeURIComponent(runId)}/restore-plan`);
      setRestorePlan(plan);
      setCopiedRestoreCmd(false);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to generate backup restore plan');
    }
  }

  async function toggleMaintenance(n: NodeItem) {
    const enter = n.status !== 'maintenance';
    try {
      const res = await apiFetch<{ node_id: string; status: string }>(
        `/api/v1/nodes/${encodeURIComponent(n.id)}/maintenance`,
        { method: 'PUT', body: JSON.stringify({ maintenance: enter }) }
      );
      toast.success(`Node "${n.name}" status updated to ${res.status}.`);
      void nodesQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to update node maintenance state');
    }
  }

  async function deleteNode(n: NodeItem) {
    const ok = await confirm({
      title: `Decommission and delete node "${n.name}"?`,
      description: 'The remote agent tunnel and node registration will be revoked permanently.',
      confirmLabel: 'Delete Node',
      tone: 'danger',
    });
    if (!ok) return;
    try {
      await apiFetch(`/api/v1/nodes/${encodeURIComponent(n.id)}`, { method: 'DELETE' });
      toast.success(`Node "${n.name}" deleted.`);
      void nodesQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to delete node');
    }
  }

  async function createBackup(e: React.FormEvent) {
    e.preventDefault();
    const sid = bStackId || stacksQ.data?.[0]?.id;
    if (!sid) {
      toast.error('Create or adopt a stack before adding a backup policy.');
      return;
    }
    try {
      await apiFetch('/api/v1/backups/configs', {
        method: 'POST',
        body: JSON.stringify({
          stack_id: sid,
          schedule_cron: bCron.trim() || '0 2 * * *',
          s3_endpoint: bEndpoint.trim(),
          s3_bucket: bBucket.trim(),
          retention_days: Math.max(1, Number(bRetention) || 14),
          db_type: bDBType,
          db_service: bDBType === 'none' ? '' : bDBSvc.trim(),
          s3_access_key: bAccessKey.trim(),
          s3_secret_key: bSecretKey,
          restic_password: bRepoPassword,
        }),
      });
      setBAccessKey('');
      setBSecretKey('');
      setBRepoPassword('');
      toast.success('Backup policy saved.');
      void backupsQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to create backup policy');
    }
  }

  // Credentials are write-only: blank fields keep what is stored.
  async function saveBackupCredentials(e: React.FormEvent) {
    e.preventDefault();
    try {
      await apiFetch(`/api/v1/backups/configs/${encodeURIComponent(credsForId)}/credentials`, {
        method: 'PUT',
        body: JSON.stringify({ s3_access_key: cAccessKey.trim(), s3_secret_key: cSecretKey, restic_password: cRepoPassword }),
      });
      setCredsForId('');
      setCAccessKey('');
      setCSecretKey('');
      setCRepoPassword('');
      toast.success('Backup credentials saved.');
      void backupsQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to save backup credentials');
    }
  }

  async function runBackupNow(id: string) {
    setRunningBackupId(id);
    try {
      await apiFetch(`/api/v1/backups/${encodeURIComponent(id)}/run`, { method: 'POST' });
      toast.success('Snapshot job enqueued.');
      void backupRunsQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to trigger backup snapshot');
    } finally {
      setRunningBackupId('');
    }
  }

  async function deleteBackupConfig(id: string, bucket: string) {
    const ok = await confirm({
      title: `Delete backup policy targeting "s3://${bucket}"?`,
      description: 'Scheduled Restic/DB snapshots for this policy will stop; existing S3 snapshots remain.',
      confirmLabel: 'Delete Policy',
      tone: 'danger',
    });
    if (!ok) return;
    try {
      await apiFetch(`/api/v1/backups/configs/${encodeURIComponent(id)}`, { method: 'DELETE' });
      toast.success('Backup policy deleted.');
      void backupsQ.refetch();
      void backupRunsQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to delete backup policy');
    }
  }

  const visibleNodes = useMemo(() => {
    const raw = nodesQ.data || [];
    const q = nodeSearch.trim().toLowerCase();
    return raw.filter((n) => {
      const r = (n.role || '').toLowerCase();
      const s = (n.status || '').toLowerCase();
      if (roleFilter !== 'all' && !r.includes(roleFilter)) return false;
      if (statusFilter === 'online' && s !== 'online') return false;
      if (statusFilter === 'maintenance' && s !== 'maintenance') return false;
      if (statusFilter === 'offline' && (s === 'online' || s === 'maintenance')) return false;
      if (!q) return true;
      return `${n.name} ${r} ${s} ${n.id}`.toLowerCase().includes(q);
    });
  }, [nodesQ.data, nodeSearch, roleFilter, statusFilter]);

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h2 className="text-xl font-bold">{t.nodes.title}</h2>
        <div className="flex flex-wrap items-center gap-2 text-xs">
          <div className="relative">
            <Search className="pointer-events-none absolute left-2.5 top-2 h-3.5 w-3.5 text-slate-400" />
            <input
              data-seaport-search
              type="text"
              value={nodeSearch}
              onChange={(e) => setNodeSearch(e.target.value)}
              placeholder="Filter nodes..."
              className="seaport-input w-48 py-1 pl-8 pr-7 text-xs"
            />
            {nodeSearch && (
              <button
                type="button"
                onClick={() => setNodeSearch('')}
                className="absolute right-2 top-1.5 text-slate-400 hover:text-slate-200"
                aria-label="Clear search"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            )}
          </div>
          <div className="flex rounded-lg border border-slate-800 bg-slate-950/70 p-0.5">
            {(['all', 'runtime', 'build', 'control'] as const).map((r) => (
              <button
                key={r}
                type="button"
                onClick={() => setRoleFilter(r)}
                className={`rounded-md px-2 py-1 capitalize transition ${
                  roleFilter === r ? 'bg-cyan-500/20 text-cyan-200 font-semibold' : 'text-slate-400 hover:text-slate-200'
                }`}
              >
                {r}
              </button>
            ))}
          </div>
          <div className="flex rounded-lg border border-slate-800 bg-slate-950/70 p-0.5">
            {(['all', 'online', 'maintenance', 'offline'] as const).map((s) => (
              <button
                key={s}
                type="button"
                onClick={() => setStatusFilter(s)}
                className={`rounded-md px-2 py-1 capitalize transition ${
                  statusFilter === s ? 'bg-emerald-500/20 text-emerald-200 font-semibold' : 'text-slate-400 hover:text-slate-200'
                }`}
              >
                {s}
              </button>
            ))}
          </div>
        </div>
      </div>

      <div className="seaport-card space-y-4 p-5">
        <div className="flex items-center gap-2 font-semibold"><Plus className="h-4 w-4 text-cyan-400" /> {t.nodes.addNode}</div>
        <form onSubmit={mintToken} className="grid grid-cols-1 gap-3 sm:grid-cols-3">
          <input className="seaport-input" placeholder="edge-node-01" pattern="^[a-z0-9][a-z0-9_-]{0,62}$" required value={nodeName} onChange={(e) => setNodeName(e.target.value)} />
          <select className="seaport-input" value={nodeRole} onChange={(e) => setNodeRole(e.target.value as 'runtime' | 'build' | 'hybrid')}>
            <option value="runtime">Managed Runtime Node (Zone 2)</option>
            <option value="build">Dedicated Build Server (Zone 3)</option>
            <option value="hybrid">Hybrid Node</option>
          </select>
          <button type="submit" className="seaport-btn-primary">Generate One-Line Installer</button>
        </form>
        {joinOutput && (
          <div className="rounded-lg border border-cyan-500/30 bg-slate-950 p-3 text-xs">
            <div className="mb-2 flex items-center justify-between gap-2 text-slate-400">
              <span>Run on your Linux VPS behind NAT/Firewall (zero inbound ports required):</span>
              <button type="button" onClick={handleCopyScript} className="seaport-btn-secondary py-1 text-[11px]">
                {copiedScript ? <Check className="h-3 w-3 text-emerald-400" /> : <Copy className="h-3 w-3" />}
                {copiedScript ? 'Copied' : 'Copy'}
              </button>
            </div>
            <pre className="overflow-auto font-mono text-emerald-300">{joinOutput.install_script}</pre>
          </div>
        )}
      </div>

      {nodesQ.isLoading ? (
        <StatCardsSkeleton count={2} />
      ) : (
        <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
          {visibleNodes.map((n) => (
            <div key={n.id} className="seaport-card flex flex-wrap items-center justify-between gap-2 p-4">
              <div className="flex items-center gap-3">
                <Server className="h-5 w-5 text-cyan-400" />
                <div>
                  <div className="flex flex-wrap items-center gap-1.5 font-semibold text-slate-100">
                    <span>{n.name}</span>
                    <span className="rounded bg-slate-800 px-2 py-0.5 text-[10px]">{n.role}</span>
                    {n.status === 'maintenance' && (
                      <span className="rounded-full border border-amber-500/40 bg-amber-500/15 px-2 py-0.5 text-[10px] font-semibold text-amber-300">
                        Cordoned • HTTP 409
                      </span>
                    )}
                  </div>
                  <div className="mt-0.5 flex flex-wrap items-center gap-2 text-xs text-slate-400">
                    <span className="inline-flex items-center gap-1.5">
                      {n.status === 'online' && <span className="seaport-pulse-dot" />}
                      <span className={n.status === 'online' ? 'text-emerald-400 font-medium' : n.status === 'maintenance' ? 'text-amber-300 font-medium' : 'text-rose-300 font-medium'}>
                        {n.status}
                      </span>
                    </span>
                    <span className="text-slate-500">•</span>
                    <span className="tabular-nums text-[11px] text-slate-400">
                      seen {formatRelativeSeen(n.last_seen_at)}
                    </span>
                  </div>
                </div>
              </div>
              <div className="flex flex-wrap items-center gap-2">
                <button type="button" onClick={() => void toggleMaintenance(n)} className="seaport-btn-secondary px-2.5 py-1 text-xs text-amber-300">
                  {n.status === 'maintenance' ? 'Resume' : 'Cordon'}
                </button>
                <button type="button" onClick={() => void loadTelemetry(n.id)} className="seaport-btn-secondary text-xs">
                  <Activity className="h-3.5 w-3.5" /> {t.nodes.telemetry}
                </button>
                {n.id !== 'local-node' && (
                  <button
                    type="button"
                    onClick={() => void deleteNode(n)}
                    className="seaport-btn-danger px-2 py-1"
                    title="Delete node"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                )}
              </div>
            </div>
          ))}
        </div>
      )}

      {telemetry && (
        <div className="seaport-card grid grid-cols-1 gap-4 p-4 text-xs sm:grid-cols-3">
          <div>
            <div className="text-slate-400">Actual Working Memory</div>
            <div className="text-lg font-bold tabular-nums">{(Number(telemetry.memory_actual ?? 0) / (1024 * 1024)).toFixed(1)} MB</div>
          </div>
          <div>
            <div className="text-slate-400">Shmem Ratio (&gt;25% Alert)</div>
            <div className={`text-lg font-bold tabular-nums ${telemetry.high_shmem_alert ? 'text-rose-400' : 'text-emerald-400'}`}>
              {Number(telemetry.shmem_ratio_pct ?? 0).toFixed(1)}% {telemetry.high_shmem_alert ? '⚠ High Shmem Usage' : ''}
            </div>
          </div>
          <div>
            <div className="text-slate-400">CFS CPU Throttling (&gt;5% Alert)</div>
            <div className={`text-lg font-bold tabular-nums ${telemetry.cfs_throttle_alert ? 'text-amber-400' : 'text-emerald-400'}`}>
              {Number(telemetry.cfs_throttle_pct ?? 0).toFixed(1)}%
            </div>
          </div>
        </div>
      )}

      <div className="seaport-card space-y-4 p-5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2 font-semibold">
            <Activity className="h-4 w-4 text-emerald-400" /> FinOps 30-Day Telemetry &amp; Right-Sizing Advisor
          </div>
          {finopsQ.data && (
            <span className="rounded bg-emerald-500/15 px-2.5 py-1 text-xs font-semibold text-emerald-300">
              Est. Monthly Savings: ${Number(finopsQ.data.total_estimated_monthly_savings_usd ?? 0).toFixed(2)}/mo
            </span>
          )}
        </div>

        {(historyQ.data?.items || []).length > 0 && (() => {
          const pts = historyQ.data?.items || [];
          const vals = pts.map((p) => (p.memory_actual || p.memory_current || 0) / (1024 * 1024));
          const p95MiB = (historyQ.data?.report?.mem_p95_bytes || 0) / (1024 * 1024);
          const maxV = Math.max(...vals, p95MiB, 1);
          const minV = Math.min(...vals, 0);
          const span = Math.max(maxV - minV, 1);
          const w = 320;
          const h = 56;
          const pointCoords = vals.map((v, i) => {
            const x = vals.length === 1 ? w / 2 : (i / (vals.length - 1)) * w;
            const y = h - 6 - ((v - minV) / span) * (h - 12);
            return { x: Number(x.toFixed(1)), y: Number(y.toFixed(1)) };
          });
          const coords = pointCoords.map((p) => `${p.x},${p.y}`).join(' ');
          const areaCoords = pointCoords.length > 1 ? `0,${h} ${coords} ${w},${h}` : '';
          const p95Y = Number((h - 6 - ((p95MiB - minV) / span) * (h - 12)).toFixed(1));
          return (
            <div className="rounded-lg border border-slate-800 bg-slate-950/70 p-3 text-xs">
              <div className="mb-1.5 flex items-center justify-between text-slate-400">
                <span>Memory Trend ({pts.length} samples • node {historyQ.data?.report?.node_name || historyNodeId})</span>
                <span className="font-mono tabular-nums text-cyan-300">
                  P50 {((historyQ.data?.report?.mem_p50_bytes || 0) / (1024 * 1024)).toFixed(0)} MiB | P95 {p95MiB.toFixed(0)} MiB
                </span>
              </div>
              <svg viewBox={`0 0 ${w} ${h}`} className="h-14 w-full overflow-visible">
                <defs>
                  <linearGradient id="nodesSparkGrad" x1="0" y1="0" x2="0" y2="1">
                    <stop offset="0%" stopColor="#22d3ee" stopOpacity="0.32" />
                    <stop offset="100%" stopColor="#22d3ee" stopOpacity="0.02" />
                  </linearGradient>
                </defs>
                {p95MiB > 0 && (
                  <line x1={0} y1={p95Y} x2={w} y2={p95Y} stroke="#f59e0b" strokeDasharray="4 4" strokeOpacity="0.6" strokeWidth="1" />
                )}
                {areaCoords && <polygon fill="url(#nodesSparkGrad)" points={areaCoords} />}
                <polyline fill="none" stroke="#22d3ee" strokeWidth="2" points={coords} />
              </svg>
            </div>
          );
        })()}

        <div className="space-y-2 text-xs">
          {(finopsQ.data?.nodes || []).map((rep) => (
            <div key={rep.node_id} className="space-y-2 rounded-lg border border-slate-800 bg-slate-950/70 p-3">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    onClick={() => setSelectedHistoryNodeId(rep.node_id)}
                    className="font-semibold text-slate-100 hover:text-cyan-300"
                  >
                    {rep.node_name || rep.node_id}
                  </button>
                  <span className={`rounded px-2 py-0.5 text-[10px] font-semibold uppercase ${
                    rep.status === 'scale_up'
                      ? 'bg-rose-500/20 text-rose-300'
                      : rep.status === 'downsize'
                      ? 'bg-emerald-500/20 text-emerald-300'
                      : rep.status === 'right_sized'
                      ? 'bg-cyan-500/20 text-cyan-300'
                      : 'bg-slate-800 text-slate-400'
                  }`}>
                    {String(rep.status || '').replace('_', ' ')}
                  </span>
                </div>
                <div className="flex flex-wrap items-center gap-3 font-mono text-[11px] tabular-nums text-slate-400">
                  <span>P50 {(Number(rep.mem_p50_bytes ?? 0) / (1024 * 1024)).toFixed(0)} MiB</span>
                  <span>P95 {(Number(rep.mem_p95_bytes ?? 0) / (1024 * 1024)).toFixed(0)} MiB</span>
                  <span>Max {(Number(rep.mem_max_bytes ?? 0) / (1024 * 1024)).toFixed(0)} MiB</span>
                  <span>Peak CFS {Number(rep.peak_cfs_throttle_pct ?? 0).toFixed(1)}%</span>
                  {Number(rep.estimated_monthly_savings_usd ?? 0) > 0 && (
                    <span className="text-emerald-300">-${Number(rep.estimated_monthly_savings_usd ?? 0).toFixed(2)}/mo</span>
                  )}
                </div>
              </div>
              <div className="text-slate-300">{rep.recommendation}</div>
              {rep.compose_snippet && (
                <div className="flex items-start justify-between gap-2 rounded border border-slate-800 bg-slate-900/70 p-2 font-mono text-[11px] text-emerald-300">
                  <pre className="overflow-auto">{rep.compose_snippet}</pre>
                  <button
                    type="button"
                    onClick={() => copyComposeSnippet(rep.node_id, rep.compose_snippet)}
                    className="seaport-btn-secondary shrink-0 px-2 py-1 text-[10px]"
                  >
                    {copiedSnippetId === rep.node_id ? <Check className="h-3 w-3 text-emerald-400" /> : <Copy className="h-3 w-3" />}
                    {copiedSnippetId === rep.node_id ? 'Copied' : 'Copy Limit'}
                  </button>
                </div>
              )}
            </div>
          ))}
          {(finopsQ.data?.nodes || []).length === 0 && (
            <div className="text-xs text-slate-500">No nodes registered in this organization yet.</div>
          )}
        </div>
      </div>

      <div className="seaport-card space-y-4 p-5">
        <div className="flex items-center gap-2 font-semibold"><HardDrive className="h-4 w-4 text-emerald-400" /> {t.nodes.backups}</div>
        <form onSubmit={createBackup} className="grid grid-cols-1 gap-3 text-xs sm:grid-cols-2 lg:grid-cols-4">
          <label className="space-y-1">
            <span className="block text-[11px] text-slate-400">Target Stack</span>
            <select className="seaport-input w-full" value={bStackId} onChange={(e) => setBStackId(e.target.value)}>
              {(stacksQ.data || []).map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
            </select>
          </label>
          <label className="space-y-1">
            <span className="block text-[11px] text-slate-400">S3 Endpoint</span>
            <input className="seaport-input w-full" placeholder="https://s3.example.com" value={bEndpoint} onChange={(e) => setBEndpoint(e.target.value)} />
          </label>
          <label className="space-y-1">
            <span className="block text-[11px] text-slate-400">S3 Bucket</span>
            <input className="seaport-input w-full" placeholder="seaport-backups" value={bBucket} onChange={(e) => setBBucket(e.target.value)} />
          </label>
          <label className="space-y-1">
            <span className="block text-[11px] text-slate-400">Database Hook</span>
            <select className="seaport-input w-full" value={bDBType} onChange={(e) => setBDBType(e.target.value)}>
              <option value="postgres">PostgreSQL (pg_dump)</option>
              <option value="mariadb">MariaDB (--single-transaction)</option>
              <option value="mongodb">MongoDB (mongodump)</option>
              <option value="none">Files Only (Restic)</option>
            </select>
          </label>
          <label className="space-y-1">
            <span className="block text-[11px] text-slate-400">DB Service Name</span>
            <input
              className="seaport-input w-full"
              placeholder="db"
              title="Name of the database service in this stack's compose file (a container name of this stack also works)"
              disabled={bDBType === 'none'}
              value={bDBSvc}
              onChange={(e) => setBDBSvc(e.target.value)}
            />
          </label>
          <label className="space-y-1">
            <span className="block text-[11px] text-slate-400">Cron Schedule</span>
            <input className="seaport-input w-full font-mono" placeholder="0 2 * * *" value={bCron} onChange={(e) => setBCron(e.target.value)} />
          </label>
          <label className="space-y-1">
            <span className="block text-[11px] text-slate-400">Retention (days)</span>
            <input
              type="number"
              min={1}
              className="seaport-input w-full tabular-nums"
              value={bRetention}
              onChange={(e) => setBRetention(Number(e.target.value))}
            />
          </label>
          <label className="space-y-1">
            <span className="block text-[11px] text-slate-400">S3 Access Key</span>
            <input className="seaport-input w-full" autoComplete="off" placeholder="optional with an instance role" value={bAccessKey} onChange={(e) => setBAccessKey(e.target.value)} />
          </label>
          <label className="space-y-1">
            <span className="block text-[11px] text-slate-400">S3 Secret Key</span>
            <input type="password" className="seaport-input w-full" autoComplete="new-password" value={bSecretKey} onChange={(e) => setBSecretKey(e.target.value)} />
          </label>
          <label className="space-y-1">
            <span className="block text-[11px] text-slate-400">Repository Password</span>
            <input type="password" className="seaport-input w-full" autoComplete="new-password" placeholder="encrypts the snapshots" value={bRepoPassword} onChange={(e) => setBRepoPassword(e.target.value)} />
          </label>
          <div className="flex items-end">
            <button type="submit" className="seaport-btn-primary w-full justify-center">Add Policy</button>
          </div>
          <div className="text-[11px] text-slate-400 sm:col-span-2 lg:col-span-4">
            Keys and password are stored encrypted and never shown again. Keep the repository password somewhere safe as well: without it no snapshot can be
            restored. Policies that use the same bucket share one repository and therefore one password. A snapshot holds the stack folder and the database
            dump; named Docker volumes are not included. Old snapshots are not deleted automatically yet.
          </div>
        </form>
        <div className="space-y-2 text-xs">
          {(backupsQ.data || []).map((b) => (
            <div key={b.id} className="flex items-center justify-between gap-2 rounded border border-slate-800 bg-slate-950/70 px-3 py-2">
              <span className="font-mono">
                {b.db_type}
                {b.db_service ? ` (${b.db_service})` : ''} → s3://{b.s3_bucket} ({b.schedule_cron})
                <span className={`ml-2 rounded px-1.5 py-0.5 text-[10px] ${b.has_restic_password ? 'bg-emerald-500/15 text-emerald-300' : 'bg-amber-500/15 text-amber-300'}`}>
                  {b.has_restic_password ? 'password set' : 'no password'}
                </span>
                <span className={`ml-1 rounded px-1.5 py-0.5 text-[10px] ${b.has_s3_credentials ? 'bg-emerald-500/15 text-emerald-300' : 'bg-slate-800 text-slate-400'}`}>
                  {b.has_s3_credentials ? 'S3 keys set' : 'S3 keys from node'}
                </span>
              </span>
              <div className="flex items-center gap-2">
                <button
                  type="button"
                  onClick={() => setCredsForId(credsForId === b.id ? '' : b.id)}
                  className="seaport-btn-secondary px-2.5 py-1 text-xs"
                >
                  Credentials
                </button>
                <button
                  type="button"
                  disabled={runningBackupId === b.id}
                  onClick={() => runBackupNow(b.id)}
                  className="seaport-btn-secondary px-2.5 py-1 text-xs disabled:opacity-50"
                >
                  {runningBackupId === b.id ? 'Starting...' : 'Trigger Snapshot'}
                </button>
                <button
                  type="button"
                  onClick={() => void deleteBackupConfig(b.id, b.s3_bucket)}
                  className="seaport-btn-danger px-2 py-1"
                  title="Delete backup policy"
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              </div>
            </div>
          ))}
          {credsForId && (
            <form onSubmit={saveBackupCredentials} className="grid grid-cols-1 gap-2 rounded border border-cyan-500/30 bg-slate-950 p-3 sm:grid-cols-4">
              <input className="seaport-input" autoComplete="off" placeholder="S3 access key" value={cAccessKey} onChange={(e) => setCAccessKey(e.target.value)} />
              <input type="password" className="seaport-input" autoComplete="new-password" placeholder="S3 secret key" value={cSecretKey} onChange={(e) => setCSecretKey(e.target.value)} />
              <input type="password" className="seaport-input" autoComplete="new-password" placeholder="Repository password" value={cRepoPassword} onChange={(e) => setCRepoPassword(e.target.value)} />
              <button type="submit" className="seaport-btn-primary justify-center">Save Credentials</button>
              <div className="text-[11px] text-slate-400 sm:col-span-4">Blank fields keep the stored value. The repository password must be the one the bucket was first used with.</div>
            </form>
          )}
        </div>

        <div className="border-t border-slate-800 pt-3">
          <div className="mb-2 text-xs font-semibold uppercase text-slate-400">Backup Runs History</div>
          {backupRunsQ.isLoading ? (
            <TableRowsSkeleton rows={3} cols={6} />
          ) : (backupRunsQ.data || []).length === 0 ? (
            <div className="text-xs text-slate-400">No backup runs recorded yet.</div>
          ) : (
            <div className="max-h-56 overflow-auto text-xs">
              <table className="w-full text-left">
                <thead className="border-b border-slate-800 text-slate-400">
                  <tr>
                    <th className="py-1.5">Status</th>
                    <th>Kind</th>
                    <th>Snapshot ID</th>
                    <th>Size</th>
                    <th>Duration</th>
                    <th>Message</th>
                    <th>Time</th>
                    <th className="text-right">DR Runbook</th>
                  </tr>
                </thead>
                <tbody>
                  {(backupRunsQ.data || []).map((run) => (
                    <tr key={run.id} className="border-b border-slate-900">
                      <td className="py-1.5">
                        <span className={`rounded px-1.5 py-0.5 text-[10px] ${
                          run.status === 'completed' || run.status === 'success' || run.status === 'succeeded'
                            ? 'bg-emerald-500/15 text-emerald-300'
                            : run.status === 'failed'
                            ? 'bg-rose-500/15 text-rose-300'
                            : 'bg-slate-800 text-cyan-300'
                        }`}>
                          {run.status}
                        </span>
                      </td>
                      <td className="font-mono text-slate-300">{run.kind}</td>
                      <td className="font-mono text-slate-400 tabular-nums" title={run.snapshot_id || 'No snapshot was stored by this run'}>{run.snapshot_id ? run.snapshot_id.slice(0, 8) : '-'}</td>
                      <td className="text-slate-400 tabular-nums">{(Number(run.size_bytes ?? 0) / 1024).toFixed(1)} KB</td>
                      <td className="text-slate-400 tabular-nums">{run.duration_ms} ms</td>
                      <td className="max-w-xs truncate text-slate-400" title={run.message}>{run.message || '-'}</td>
                      <td className="text-slate-400 tabular-nums">{run.created_at ? new Date(run.created_at).toLocaleString() : '-'}</td>
                      <td className="py-1 text-right">
                        <button
                          type="button"
                          onClick={() => void loadRestorePlan(run.id)}
                          className="seaport-btn-secondary px-2 py-0.5 text-[10px] text-cyan-300"
                        >
                          Restore Plan
                        </button>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
          {restorePlan && (
            <div className="mt-3 space-y-2 rounded-lg border border-cyan-500/30 bg-slate-950 p-3 text-xs">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <span className="font-semibold text-cyan-300">
                  Disaster Recovery Runbook: {restorePlan.stack_name} ({restorePlan.snapshot_id ? restorePlan.snapshot_id.slice(0, 8) : 'no snapshot'})
                </span>
                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    disabled={restorePlan.restorable === false}
                    onClick={async () => {
                      const script = [restorePlan.env_setup_cmd, restorePlan.restic_restore_cmd, restorePlan.verify_cmd, restorePlan.db_restore_cmd].filter(Boolean).join('\n');
                      const ok = await copyToClipboard(script);
                      if (ok) {
                        setCopiedRestoreCmd(true);
                        setTimeout(() => setCopiedRestoreCmd(false), 2000);
                      }
                    }}
                    className="seaport-btn-secondary py-1 text-[10px]"
                  >
                    {copiedRestoreCmd ? <Check className="h-3 w-3 text-emerald-400" /> : <Copy className="h-3 w-3" />}
                    {copiedRestoreCmd ? 'Copied' : 'Copy Commands'}
                  </button>
                  <button type="button" onClick={() => setRestorePlan(null)} className="text-slate-400 hover:text-slate-200">Close</button>
                </div>
              </div>
              {restorePlan.restorable !== false && (
                <pre className="overflow-auto font-mono text-[11px] text-emerald-300">
                  {[restorePlan.env_setup_cmd, restorePlan.restic_restore_cmd, restorePlan.verify_cmd, restorePlan.db_restore_cmd].filter(Boolean).join('\n')}
                </pre>
              )}
              <div className="text-[11px] text-slate-400">{restorePlan.note}</div>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
