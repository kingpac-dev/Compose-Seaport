import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { ArrowRightLeft, CheckCircle2, Link2, ShieldAlert } from 'lucide-react';
import { apiFetch, type NodeItem } from '../api/client';
import { useI18n } from '../i18n';

interface Props {
  orgId: string;
  envId: string;
  projectSlug: string;
  onTakeoverDone: () => void;
  onOpenEndpoints?: () => void;
}

export function PortainerBridgePage({ orgId, envId, projectSlug, onTakeoverDone, onOpenEndpoints }: Props) {
  const { t } = useI18n();
  const [name, setName] = useState('Primary Portainer');
  const [baseURL, setBaseURL] = useState('https://portainer.internal:9443');
  const [apiKey, setApiKey] = useState('');
  const [allowInsecure, setAllowInsecure] = useState(true);
  const [selectedConn, setSelectedConn] = useState('');
  const [auditReport, setAuditReport] = useState<{
    portainer_stack_id: number;
    stack_name: string;
    ready: boolean;
    score: number;
    issues: Array<{ severity: string; code: string; message: string; advice: string }>;
    compose_yaml: string;
  } | null>(null);
  const [statusMsg, setStatusMsg] = useState('');

  const connsQ = useQuery({
    queryKey: ['portainer_conns', orgId],
    queryFn: () => apiFetch<Array<{ id: string; name: string; base_url: string; status: string }>>(`/api/v1/portainer/connections?org_id=${orgId}`),
    enabled: !!orgId,
  });
  const nodesQ = useQuery({ queryKey: ['nodes'], queryFn: () => apiFetch<NodeItem[]>('/api/v1/nodes') });

  const activeConnId = selectedConn || connsQ.data?.[0]?.id || '';
  const stacksQ = useQuery({
    queryKey: ['portainer_stacks', activeConnId],
    queryFn: () => apiFetch<Array<{ Id: number; Name: string; Type: number; EndpointId: number; Status: number }>>(`/api/v1/portainer/${activeConnId}/stacks?org_id=${orgId}`),
    enabled: !!activeConnId,
  });

  async function handleConnect(e: React.FormEvent) {
    e.preventDefault();
    const res = await apiFetch<{ id: string; status: string }>('/api/v1/portainer/connections', {
      method: 'POST',
      body: JSON.stringify({ org_id: orgId, name, base_url: baseURL, api_key: apiKey, allow_insecure_tls: allowInsecure }),
    });
    setApiKey('');
    setSelectedConn(res.id);
    setStatusMsg(`Portainer server linked (status: ${res.status}). API key stored with AES-256-GCM Envelope Encryption.`);
    void connsQ.refetch();
  }

  async function runAudit(stackId: number) {
    const rep = await apiFetch<typeof auditReport>(`/api/v1/portainer/${activeConnId}/stacks/${stackId}/audit?org_id=${orgId}`);
    setAuditReport(rep);
  }

  async function executeTakeover(stackId: number, stackName: string) {
    const slug = stackName.toLowerCase().replace(/[^a-z0-9_-]/g, '-');
    const targetNode = nodesQ.data?.[0]?.id || 'local-node';
    await apiFetch('/api/v1/portainer/takeover', {
      method: 'POST',
      body: JSON.stringify({
        org_id: orgId,
        connection_id: activeConnId,
        portainer_stack_id: stackId,
        target_env_id: envId,
        target_node_id: targetNode,
        project_slug: projectSlug || 'default',
        stack_slug: slug,
      }),
    });
    setStatusMsg(`Adopted "${stackName}" into File-First (/opt/stacks) without stopping running containers.`);
    onTakeoverDone();
  }

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 className="text-xl font-bold">{t.portainer.title}</h2>
          <p className="text-xs text-slate-400">{t.portainer.subtitle}</p>
        </div>
        <div className="flex gap-2">
          <button
            type="button"
            onClick={async () => {
              const sum = await apiFetch<{ endpoints_synced: number; groups_synced: number; tags_synced: number }>(
                '/api/v1/endpoints/sync-portainer',
                { method: 'POST', body: JSON.stringify({ org_id: orgId, connection_id: activeConnId }) }
              );
              setStatusMsg(`Synced ${sum.endpoints_synced} Environments, ${sum.groups_synced} Groups, and ${sum.tags_synced} Tags to /endpoints.`);
            }}
            className="seaport-btn-primary text-xs"
          >
            Sync Environments to /endpoints
          </button>
          {onOpenEndpoints && (
            <button type="button" onClick={onOpenEndpoints} className="seaport-btn-secondary text-xs">
              Open /endpoints
            </button>
          )}
        </div>
      </div>

      <form onSubmit={handleConnect} className="seaport-card space-y-3 p-5 text-xs">
        <div className="flex items-center gap-2 text-sm font-semibold"><Link2 className="h-4 w-4 text-cyan-400" /> {t.portainer.connectBtn}</div>
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
          <input className="seaport-input" placeholder="Connection Name" required value={name} onChange={(e) => setName(e.target.value)} />
          <input className="seaport-input" placeholder="https://portainer.example.com:9443" required value={baseURL} onChange={(e) => setBaseURL(e.target.value)} />
          <input className="seaport-input" type="password" placeholder="Portainer X-API-Key (ptr_...)" required value={apiKey} onChange={(e) => setApiKey(e.target.value)} />
        </div>
        <div className="flex items-center justify-between">
          <label className="flex items-center gap-2 text-slate-300">
            <input type="checkbox" checked={allowInsecure} onChange={(e) => setAllowInsecure(e.target.checked)} />
            Allow self-signed TLS / Private LAN Portainer endpoint
          </label>
          <button type="submit" className="seaport-btn-primary">{t.portainer.connectBtn}</button>
        </div>
      </form>

      {statusMsg && <div className="rounded-lg border border-emerald-500/30 bg-emerald-500/10 p-3 text-xs text-emerald-300">{statusMsg}</div>}

      <div className="grid grid-cols-1 gap-6 lg:grid-cols-2">
        <div className="seaport-card space-y-3 p-5 text-xs">
          <div className="font-semibold">Connected Portainer Servers & Stacks</div>
          <div className="flex flex-wrap gap-2">
            {(connsQ.data || []).map((c) => (
              <button
                key={c.id}
                type="button"
                onClick={() => setSelectedConn(c.id)}
                className={`rounded-lg border px-3 py-1.5 ${activeConnId === c.id ? 'border-cyan-500 bg-cyan-500/15 text-cyan-200' : 'border-slate-800 bg-slate-950'}`}
              >
                {c.name} ({c.status})
              </button>
            ))}
          </div>
          <div className="space-y-2">
            {(stacksQ.data || []).map((st) => (
              <div key={st.Id} className="flex items-center justify-between rounded-lg border border-slate-800 bg-slate-950/70 p-3">
                <div>
                  <div className="font-semibold text-slate-200">{st.Name}</div>
                  <div className="text-slate-500">Endpoint #{st.EndpointId} | Type={st.Type === 1 ? 'Swarm' : 'Compose'}</div>
                </div>
                <div className="flex gap-2">
                  <button type="button" onClick={() => runAudit(st.Id)} className="seaport-btn-secondary px-2.5 py-1">
                    {t.portainer.auditBtn}
                  </button>
                  <button type="button" onClick={() => executeTakeover(st.Id, st.Name)} className="seaport-btn-primary px-2.5 py-1">
                    <ArrowRightLeft className="h-3.5 w-3.5" /> {t.portainer.takeoverBtn}
                  </button>
                </div>
              </div>
            ))}
            {activeConnId && (stacksQ.data || []).length === 0 && (
              <div className="text-slate-500">No stacks returned (check Portainer server reachability or token permissions).</div>
            )}
          </div>
        </div>

        <div className="seaport-card space-y-3 p-5 text-xs">
          <div className="font-semibold">Dry-Run Migration Readiness Report</div>
          {!auditReport ? (
            <div className="text-slate-500">Select a Portainer stack and click "{t.portainer.auditBtn}" to inspect relative mounts, external networks, and Swarm readiness.</div>
          ) : (
            <div className="space-y-3">
              <div className="flex items-center justify-between rounded-lg border border-slate-800 bg-slate-950 p-3">
                <span className="font-semibold text-slate-200">{auditReport.stack_name}</span>
                <span className="flex items-center gap-1 font-bold text-cyan-300">
                  {auditReport.ready ? <CheckCircle2 className="h-4 w-4 text-emerald-400" /> : <ShieldAlert className="h-4 w-4 text-amber-400" />}
                  Score: {auditReport.score}/100
                </span>
              </div>
              {auditReport.issues.map((iss, i) => (
                <div key={i} className="rounded border border-amber-500/30 bg-amber-500/10 p-2.5">
                  <div className="font-semibold text-amber-300">[{iss.severity}] {iss.code}</div>
                  <div className="text-slate-200">{iss.message}</div>
                  <div className="mt-1 text-slate-400">Advice: {iss.advice}</div>
                </div>
              ))}
              <pre className="max-h-48 overflow-auto rounded border border-slate-800 bg-slate-950 p-2.5 font-mono text-emerald-300">
                {auditReport.compose_yaml}
              </pre>
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
