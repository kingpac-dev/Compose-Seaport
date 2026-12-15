import { useEffect, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Activity, Check, Copy, HardDrive, Plus, Server, Trash2 } from 'lucide-react';
import { apiFetch, type BackupRunItem, type FinOpsNodeReport, type FinOpsSummary, type NodeItem, type StackItem, type TelemetryHistoryPoint } from '../api/client';
import { copyToClipboard } from '../api/clipboard';
import { useI18n } from '../i18n';

interface Props {
  orgId: string;
}

export function NodesPage({ orgId }: Props) {
  const { t } = useI18n();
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
  const [bDBSvc, setBDBSvc] = useState('app-postgres-1');
  const [bCron, setBCron] = useState('0 2 * * *');
  const [bRetention, setBRetention] = useState(14);
  const [runningBackupId, setRunningBackupId] = useState('');
  const [selectedHistoryNodeId, setSelectedHistoryNodeId] = useState('');
  const [copiedSnippetId, setCopiedSnippetId] = useState('');
  const [restorePlan, setRestorePlan] = useState<{
    run_id: string;
    stack_name: string;
    snapshot_id: string;
    restic_restore_cmd: string;
    db_restore_cmd: string;
    verify_cmd: string;
    note: string;
  } | null>(null);
  const [copiedRestoreCmd, setCopiedRestoreCmd] = useState(false);
  const [statusMsg, setStatusMsg] = useState('');
  const [errorMsg, setErrorMsg] = useState('');

  const orgQS = orgId ? `?org_id=${encodeURIComponent(orgId)}` : '';

  useEffect(() => {
    setJoinOutput(null);
    setTelemetry(null);
    setBStackId('');
    setSelectedHistoryNodeId('');
    setRestorePlan(null);
    setStatusMsg('');
    setErrorMsg('');
  }, [orgId]);

  const nodesQ = useQuery({ queryKey: ['nodes', orgId], queryFn: () => apiFetch<NodeItem[]>(`/api/v1/nodes${orgQS}`) });
  const stacksQ = useQuery({ queryKey: ['stacks', orgId], queryFn: () => apiFetch<StackItem[]>(`/api/v1/stacks${orgQS}`) });
  const backupsQ = useQuery({
    queryKey: ['backups', orgId],
    queryFn: () => apiFetch<Array<{ id: string; stack_id: string; schedule_cron: string; s3_bucket: string; db_type: string; db_service?: string; retention_days?: number }>>(`/api/v1/backups/configs${orgQS}`),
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
    setErrorMsg('');
    setStatusMsg('');
    try {
      const res = await apiFetch<typeof joinOutput>('/api/v1/nodes/tokens', {
        method: 'POST',
        body: JSON.stringify({ org_id: orgId, node_name: nodeName, role: nodeRole }),
      });
      setJoinOutput(res);
      setCopiedScript(false);
      setNodeName('');
      void nodesQ.refetch();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : 'Failed to generate node installer token');
    }
  }

  async function handleCopyScript() {
    if (!joinOutput?.install_script) return;
    const ok = await copyToClipboard(joinOutput.install_script);
    if (ok) {
      setCopiedScript(true);
      setTimeout(() => setCopiedScript(false), 2000);
    } else {
      setErrorMsg('Clipboard copy failed — copy the script manually.');
    }
  }

  async function loadTelemetry(nodeId: string) {
    setErrorMsg('');
    setSelectedHistoryNodeId(nodeId);
    try {
      const res = await apiFetch<typeof telemetry>(`/api/v1/nodes/${encodeURIComponent(nodeId)}/telemetry`);
      setTelemetry(res);
      void historyQ.refetch();
      void finopsQ.refetch();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : 'Failed to load node telemetry');
    }
  }

  async function copyComposeSnippet(nodeId: string, snippet: string) {
    const ok = await copyToClipboard(snippet);
    if (ok) {
      setCopiedSnippetId(nodeId);
      setTimeout(() => setCopiedSnippetId(''), 2000);
    } else {
      setErrorMsg('Clipboard copy failed — copy the Compose snippet manually.');
    }
  }

  async function loadRestorePlan(runId: string) {
    setErrorMsg('');
    try {
      const plan = await apiFetch<NonNullable<typeof restorePlan>>(`/api/v1/backups/runs/${encodeURIComponent(runId)}/restore-plan`);
      setRestorePlan(plan);
      setCopiedRestoreCmd(false);
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : 'Failed to generate backup restore plan');
    }
  }

  async function toggleMaintenance(n: NodeItem) {
    const enter = n.status !== 'maintenance';
    setErrorMsg('');
    setStatusMsg('');
    try {
      const res = await apiFetch<{ node_id: string; status: string }>(
        `/api/v1/nodes/${encodeURIComponent(n.id)}/maintenance`,
        { method: 'PUT', body: JSON.stringify({ maintenance: enter }) }
      );
      setStatusMsg(`Node "${n.name}" status updated to ${res.status}.`);
      void nodesQ.refetch();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : 'Failed to update node maintenance state');
    }
  }

  async function deleteNode(n: NodeItem) {
    if (!window.confirm(`Decommission and delete node "${n.name}"?`)) return;
    setErrorMsg('');
    setStatusMsg('');
    try {
      await apiFetch(`/api/v1/nodes/${encodeURIComponent(n.id)}`, { method: 'DELETE' });
      setStatusMsg(`Node "${n.name}" deleted.`);
      void nodesQ.refetch();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : 'Failed to delete node');
    }
  }

  async function createBackup(e: React.FormEvent) {
    e.preventDefault();
    const sid = bStackId || stacksQ.data?.[0]?.id;
    if (!sid) {
      setErrorMsg('Create or adopt a stack before adding a backup policy.');
      return;
    }
    setErrorMsg('');
    setStatusMsg('');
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
          db_service: bDBSvc.trim(),
        }),
      });
      setStatusMsg('Backup policy saved.');
      void backupsQ.refetch();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : 'Failed to create backup policy');
    }
  }

  async function runBackupNow(id: string) {
    setErrorMsg('');
    setStatusMsg('');
    setRunningBackupId(id);
    try {
      await apiFetch(`/api/v1/backups/${encodeURIComponent(id)}/run`, { method: 'POST' });
      setStatusMsg('Snapshot job enqueued.');
      void backupRunsQ.refetch();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : 'Failed to trigger backup snapshot');
    } finally {
      setRunningBackupId('');
    }
  }

  async function deleteBackupConfig(id: string, bucket: string) {
    if (!window.confirm(`Delete backup policy targeting "s3://${bucket}"?`)) return;
    setErrorMsg('');
    setStatusMsg('');
    try {
      await apiFetch(`/api/v1/backups/configs/${encodeURIComponent(id)}`, { method: 'DELETE' });
      setStatusMsg('Backup policy deleted.');
      void backupsQ.refetch();
      void backupRunsQ.refetch();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : 'Failed to delete backup policy');
    }
  }

  return (
    <div className="space-y-6">
      <h2 className="text-xl font-bold">{t.nodes.title}</h2>

      {errorMsg && <div className="rounded-lg border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-xs text-rose-200">{errorMsg}</div>}
      {statusMsg && <div className="rounded-lg border border-cyan-500/30 bg-cyan-500/10 px-3 py-2 text-xs text-cyan-200">{statusMsg}</div>}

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

      <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
        {(nodesQ.data || []).map((n) => (
          <div key={n.id} className="seaport-card flex flex-wrap items-center justify-between gap-2 p-4">
            <div className="flex items-center gap-3">
              <Server className="h-5 w-5 text-cyan-400" />
              <div>
                <div className="font-semibold text-slate-100">{n.name} <span className="ml-1 rounded bg-slate-800 px-2 py-0.5 text-[10px]">{n.role}</span></div>
                <div className="text-xs text-slate-400">
                  status:{' '}
                  <span className={n.status === 'online' ? 'text-emerald-400' : n.status === 'maintenance' ? 'text-amber-300' : 'text-rose-300'}>
                    {n.status}
                  </span>
                </div>
              </div>
            </div>
            <div className="flex flex-wrap items-center gap-2">
              <button type="button" onClick={() => void toggleMaintenance(n)} className="seaport-btn-secondary px-2.5 py-1 text-xs text-amber-300">
                {n.status === 'maintenance' ? 'Resume' : 'Cordon'}
              </button>
              <button type="button" onClick={() => loadTelemetry(n.id)} className="seaport-btn-secondary text-xs">
                <Activity className="h-3.5 w-3.5" /> {t.nodes.telemetry}
              </button>
              {n.id !== 'local-node' && (
                <button
                  type="button"
                  onClick={() => void deleteNode(n)}
                  className="seaport-btn-secondary px-2 py-1 text-rose-300"
                  title="Delete node"
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              )}
            </div>
          </div>
        ))}
      </div>

      {telemetry && (
        <div className="seaport-card grid grid-cols-1 gap-4 p-4 text-xs sm:grid-cols-3">
          <div>
            <div className="text-slate-400">Actual Working Memory</div>
            <div className="text-lg font-bold">{(Number(telemetry.memory_actual ?? 0) / (1024 * 1024)).toFixed(1)} MB</div>
          </div>
          <div>
            <div className="text-slate-400">Shmem Ratio (&gt;25% Alert)</div>
            <div className={`text-lg font-bold ${telemetry.high_shmem_alert ? 'text-rose-400' : 'text-emerald-400'}`}>
              {Number(telemetry.shmem_ratio_pct ?? 0).toFixed(1)}% {telemetry.high_shmem_alert ? '⚠ High Shmem Usage' : ''}
            </div>
          </div>
          <div>
            <div className="text-slate-400">CFS CPU Throttling (&gt;5% Alert)</div>
            <div className={`text-lg font-bold ${telemetry.cfs_throttle_alert ? 'text-amber-400' : 'text-emerald-400'}`}>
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
          const maxV = Math.max(...vals, 1);
          const minV = Math.min(...vals, 0);
          const span = Math.max(maxV - minV, 1);
          const w = 320;
          const h = 48;
          const coords = vals
            .map((v, i) => {
              const x = vals.length === 1 ? w / 2 : (i / (vals.length - 1)) * w;
              const y = h - 4 - ((v - minV) / span) * (h - 8);
              return `${x.toFixed(1)},${y.toFixed(1)}`;
            })
            .join(' ');
          return (
            <div className="rounded-lg border border-slate-800 bg-slate-950/70 p-3 text-xs">
              <div className="mb-1.5 flex items-center justify-between text-slate-400">
                <span>Memory Trend ({pts.length} samples • node {historyQ.data?.report?.node_name || historyNodeId})</span>
                <span className="font-mono text-cyan-300">
                  P50 {((historyQ.data?.report?.mem_p50_bytes || 0) / (1024 * 1024)).toFixed(0)} MiB | P95 {((historyQ.data?.report?.mem_p95_bytes || 0) / (1024 * 1024)).toFixed(0)} MiB
                </span>
              </div>
              <svg viewBox={`0 0 ${w} ${h}`} className="h-12 w-full overflow-visible">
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
                <div className="flex flex-wrap items-center gap-3 font-mono text-[11px] text-slate-400">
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
        <form onSubmit={createBackup} className="grid grid-cols-1 gap-2 text-xs sm:grid-cols-4 lg:grid-cols-8">
          <select className="seaport-input" value={bStackId} onChange={(e) => setBStackId(e.target.value)}>
            {(stacksQ.data || []).map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
          </select>
          <input className="seaport-input" placeholder="S3 Endpoint" value={bEndpoint} onChange={(e) => setBEndpoint(e.target.value)} />
          <input className="seaport-input" placeholder="S3 Bucket" value={bBucket} onChange={(e) => setBBucket(e.target.value)} />
          <select className="seaport-input" value={bDBType} onChange={(e) => setBDBType(e.target.value)}>
            <option value="postgres">PostgreSQL (pg_dump)</option>
            <option value="mariadb">MariaDB (--single-transaction)</option>
            <option value="mongodb">MongoDB (mongodump)</option>
            <option value="none">Files Only (Restic)</option>
          </select>
          <input className="seaport-input" placeholder="DB Service" value={bDBSvc} onChange={(e) => setBDBSvc(e.target.value)} />
          <input className="seaport-input font-mono" placeholder="0 2 * * *" value={bCron} onChange={(e) => setBCron(e.target.value)} />
          <input
            type="number"
            min={1}
            className="seaport-input"
            placeholder="Retention (days)"
            value={bRetention}
            onChange={(e) => setBRetention(Number(e.target.value))}
          />
          <button type="submit" className="seaport-btn-primary">Add Policy</button>
        </form>
        <div className="space-y-2 text-xs">
          {(backupsQ.data || []).map((b) => (
            <div key={b.id} className="flex items-center justify-between gap-2 rounded border border-slate-800 bg-slate-950/70 px-3 py-2">
              <span className="font-mono">
                {b.db_type}
                {b.db_service ? ` (${b.db_service})` : ''} → s3://{b.s3_bucket} ({b.schedule_cron}
                {b.retention_days ? `, keep ${b.retention_days}d` : ''})
              </span>
              <div className="flex items-center gap-2">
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
                  onClick={() => deleteBackupConfig(b.id, b.s3_bucket)}
                  className="seaport-btn-secondary px-2 py-1 text-rose-300"
                  title="Delete backup policy"
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              </div>
            </div>
          ))}
        </div>

        <div className="border-t border-slate-800 pt-3">
          <div className="mb-2 text-xs font-semibold uppercase text-slate-400">Backup Runs History</div>
          {(backupRunsQ.data || []).length === 0 ? (
            <div className="text-xs text-slate-500">No backup runs recorded yet.</div>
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
                      <td className="font-mono text-slate-400">{run.snapshot_id || '-'}</td>
                      <td className="text-slate-400">{(Number(run.size_bytes ?? 0) / 1024).toFixed(1)} KB</td>
                      <td className="text-slate-400">{run.duration_ms} ms</td>
                      <td className="max-w-xs truncate text-slate-400">{run.message || '-'}</td>
                      <td className="text-slate-500">{run.created_at ? new Date(run.created_at).toLocaleString() : '-'}</td>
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
                  Disaster Recovery Runbook: {restorePlan.stack_name} ({restorePlan.snapshot_id})
                </span>
                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    onClick={async () => {
                      const script = `${restorePlan.restic_restore_cmd}\n${restorePlan.db_restore_cmd}\n${restorePlan.verify_cmd}`;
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
              <pre className="overflow-auto font-mono text-[11px] text-emerald-300">
                {`${restorePlan.restic_restore_cmd}\n${restorePlan.db_restore_cmd}\n${restorePlan.verify_cmd}`}
              </pre>
              <div className="text-[11px] text-slate-400">{restorePlan.note}</div>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
