import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Activity, HardDrive, Plus, Server } from 'lucide-react';
import { apiFetch, type NodeItem, type StackItem } from '../api/client';
import { useI18n } from '../i18n';

interface Props {
  orgId: string;
}

export function NodesPage({ orgId }: Props) {
  const { t } = useI18n();
  const [nodeName, setNodeName] = useState('');
  const [nodeRole, setNodeRole] = useState<'runtime' | 'build' | 'hybrid'>('runtime');
  const [joinOutput, setJoinOutput] = useState<{ install_script: string; token: string } | null>(null);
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

  const nodesQ = useQuery({ queryKey: ['nodes'], queryFn: () => apiFetch<NodeItem[]>('/api/v1/nodes') });
  const stacksQ = useQuery({ queryKey: ['stacks'], queryFn: () => apiFetch<StackItem[]>('/api/v1/stacks') });
  const backupsQ = useQuery({ queryKey: ['backups'], queryFn: () => apiFetch<Array<{ id: string; stack_id: string; schedule_cron: string; s3_bucket: string; db_type: string }>>('/api/v1/backups/configs') });

  async function mintToken(e: React.FormEvent) {
    e.preventDefault();
    const res = await apiFetch<typeof joinOutput>('/api/v1/nodes/tokens', {
      method: 'POST',
      body: JSON.stringify({ org_id: orgId, node_name: nodeName, role: nodeRole }),
    });
    setJoinOutput(res);
    setNodeName('');
  }

  async function loadTelemetry(nodeId: string) {
    const res = await apiFetch<typeof telemetry>(`/api/v1/nodes/${nodeId}/telemetry`);
    setTelemetry(res);
  }

  async function createBackup(e: React.FormEvent) {
    e.preventDefault();
    const sid = bStackId || stacksQ.data?.[0]?.id;
    if (!sid) return;
    await apiFetch('/api/v1/backups/configs', {
      method: 'POST',
      body: JSON.stringify({
        stack_id: sid,
        schedule_cron: '0 2 * * *',
        s3_endpoint: bEndpoint,
        s3_bucket: bBucket,
        retention_days: 14,
        db_type: bDBType,
        db_service: bDBSvc,
      }),
    });
    void backupsQ.refetch();
  }

  return (
    <div className="space-y-6">
      <h2 className="text-xl font-bold">{t.nodes.title}</h2>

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
            <div className="mb-1 text-slate-400">Run on your Linux VPS behind NAT/Firewall (zero inbound ports required):</div>
            <pre className="overflow-auto font-mono text-emerald-300">{joinOutput.install_script}</pre>
          </div>
        )}
      </div>

      <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
        {(nodesQ.data || []).map((n) => (
          <div key={n.id} className="seaport-card flex items-center justify-between p-4">
            <div className="flex items-center gap-3">
              <Server className="h-5 w-5 text-cyan-400" />
              <div>
                <div className="font-semibold text-slate-100">{n.name} <span className="ml-1 rounded bg-slate-800 px-2 py-0.5 text-[10px]">{n.role}</span></div>
                <div className="text-xs text-slate-400">status: <span className="text-emerald-400">{n.status}</span></div>
              </div>
            </div>
            <button type="button" onClick={() => loadTelemetry(n.id)} className="seaport-btn-secondary text-xs">
              <Activity className="h-3.5 w-3.5" /> {t.nodes.telemetry}
            </button>
          </div>
        ))}
      </div>

      {telemetry && (
        <div className="seaport-card grid grid-cols-1 gap-4 p-4 text-xs sm:grid-cols-3">
          <div>
            <div className="text-slate-400">Actual Working Memory</div>
            <div className="text-lg font-bold">{(telemetry.memory_actual / (1024 * 1024)).toFixed(1)} MB</div>
          </div>
          <div>
            <div className="text-slate-400">Shmem Ratio (&gt;25% Alert)</div>
            <div className={`text-lg font-bold ${telemetry.high_shmem_alert ? 'text-rose-400' : 'text-emerald-400'}`}>
              {telemetry.shmem_ratio_pct.toFixed(1)}% {telemetry.high_shmem_alert ? '⚠ High Shmem Usage' : ''}
            </div>
          </div>
          <div>
            <div className="text-slate-400">CFS CPU Throttling (&gt;5% Alert)</div>
            <div className={`text-lg font-bold ${telemetry.cfs_throttle_alert ? 'text-amber-400' : 'text-emerald-400'}`}>
              {telemetry.cfs_throttle_pct.toFixed(1)}%
            </div>
          </div>
        </div>
      )}

      <div className="seaport-card space-y-4 p-5">
        <div className="flex items-center gap-2 font-semibold"><HardDrive className="h-4 w-4 text-emerald-400" /> {t.nodes.backups}</div>
        <form onSubmit={createBackup} className="grid grid-cols-1 gap-2 text-xs sm:grid-cols-5">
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
          <button type="submit" className="seaport-btn-primary">Add Policy</button>
        </form>
        <div className="space-y-2 text-xs">
          {(backupsQ.data || []).map((b) => (
            <div key={b.id} className="flex items-center justify-between rounded border border-slate-800 bg-slate-950/70 px-3 py-2">
              <span className="font-mono">{b.db_type} → s3://{b.s3_bucket} ({b.schedule_cron})</span>
              <button
                type="button"
                onClick={() => apiFetch(`/api/v1/backups/${b.id}/run`, { method: 'POST' })}
                className="seaport-btn-secondary px-2.5 py-1 text-xs"
              >
                Trigger Snapshot
              </button>
            </div>
          ))}
        </div>
      </div>
    </div>
  );
}
