import { useEffect, useState } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { ArrowRightLeft, CheckCircle2, Link2, ShieldAlert } from 'lucide-react';
import { apiFetch, type EndpointItem, type NodeItem } from '../api/client';
import { useI18n } from '../i18n';

interface Props {
  orgId: string;
  envId: string;
  projectSlug: string;
  activeEndpoint?: EndpointItem | null;
  onTakeoverDone: () => void;
  onOpenEndpoints?: () => void;
}

function toStackSlug(name: string): string {
  const cleaned = name.toLowerCase().replace(/[^a-z0-9_-]+/g, '-').replace(/^[^a-z0-9]+|-+$/g, '').slice(0, 62);
  return cleaned || 'portainer-stack';
}

export function PortainerBridgePage({ orgId, envId, projectSlug, activeEndpoint = null, onTakeoverDone, onOpenEndpoints }: Props) {
  const { t } = useI18n();
  const qc = useQueryClient();
  const [name, setName] = useState('Primary Portainer');
  const [baseURL, setBaseURL] = useState('https://portainer.internal:9443');
  const [apiKey, setApiKey] = useState('');
  const [allowInsecure, setAllowInsecure] = useState(true);
  const [selectedConn, setSelectedConn] = useState('');
  const [targetNodeId, setTargetNodeId] = useState('');
  const [auditReport, setAuditReport] = useState<{
    portainer_stack_id: number;
    stack_name: string;
    ready: boolean;
    score: number;
    issues?: Array<{ severity: string; code: string; message: string; advice: string }>;
    compose_yaml: string;
  } | null>(null);
  const [statusMsg, setStatusMsg] = useState('');
  const [errorMsg, setErrorMsg] = useState('');

  useEffect(() => {
    setSelectedConn('');
    setTargetNodeId('');
    setAuditReport(null);
    setStatusMsg('');
    setErrorMsg('');
  }, [orgId]);

  const connsQ = useQuery({
    queryKey: ['portainer_conns', orgId],
    queryFn: () => apiFetch<Array<{ id: string; name: string; base_url: string; status: string }>>(`/api/v1/portainer/connections?org_id=${encodeURIComponent(orgId)}`),
    enabled: !!orgId,
  });
  const nodesQ = useQuery({
    queryKey: ['nodes', orgId],
    queryFn: () => apiFetch<NodeItem[]>(`/api/v1/nodes?org_id=${encodeURIComponent(orgId)}`),
  });

  const activeConnId = selectedConn || connsQ.data?.[0]?.id || '';
  const stacksQ = useQuery({
    queryKey: ['portainer_stacks', activeConnId, orgId],
    queryFn: () => apiFetch<Array<{ Id: number; Name: string; Type: number; EndpointId: number; Status: number }>>(`/api/v1/portainer/${encodeURIComponent(activeConnId)}/stacks?org_id=${encodeURIComponent(orgId)}`),
    enabled: !!activeConnId && !!orgId,
  });

  async function handleConnect(e: React.FormEvent) {
    e.preventDefault();
    setErrorMsg('');
    setStatusMsg('');
    try {
      const res = await apiFetch<{ id: string; status: string }>('/api/v1/portainer/connections', {
        method: 'POST',
        body: JSON.stringify({ org_id: orgId, name, base_url: baseURL, api_key: apiKey, allow_insecure_tls: allowInsecure }),
      });
      setApiKey('');
      setSelectedConn(res.id);
      setStatusMsg(`Portainer server linked (status: ${res.status}). API key stored with AES-256-GCM Envelope Encryption.`);
      void connsQ.refetch();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : 'Failed to connect Portainer server');
    }
  }

  async function runAudit(stackId: number) {
    setErrorMsg('');
    try {
      const rep = await apiFetch<typeof auditReport>(
        `/api/v1/portainer/${encodeURIComponent(activeConnId)}/stacks/${stackId}/audit?org_id=${encodeURIComponent(orgId)}`
      );
      setAuditReport(rep);
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : 'Dry-run audit failed');
    }
  }

  async function executeTakeover(stackId: number, stackName: string) {
    setErrorMsg('');
    setStatusMsg('');
    const slug = toStackSlug(stackName);
    const targetNode = targetNodeId || activeEndpoint?.node_id || nodesQ.data?.[0]?.id || 'local-node';
    try {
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
      await qc.invalidateQueries({ queryKey: ['stacks'] });
      onTakeoverDone();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : `Takeover failed for "${stackName}"`);
    }
  }

  async function syncEnvironments() {
    if (!activeConnId) {
      setErrorMsg('Link or select a Portainer connection first.');
      return;
    }
    setErrorMsg('');
    setStatusMsg('');
    try {
      const sum = await apiFetch<{ endpoints_synced: number; groups_synced: number; tags_synced: number }>(
        '/api/v1/endpoints/sync-portainer',
        { method: 'POST', body: JSON.stringify({ org_id: orgId, connection_id: activeConnId }) }
      );
      setStatusMsg(`Synced ${sum.endpoints_synced} Environments, ${sum.groups_synced} Groups, and ${sum.tags_synced} Tags to /endpoints.`);
      await Promise.all([
        qc.invalidateQueries({ queryKey: ['endpoints_sidebar'] }),
        qc.invalidateQueries({ queryKey: ['endpoints'] }),
        qc.invalidateQueries({ queryKey: ['endpoint_groups'] }),
        qc.invalidateQueries({ queryKey: ['endpoint_tags'] }),
      ]);
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : 'Failed to sync Portainer environments');
    }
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
            disabled={!activeConnId}
            onClick={syncEnvironments}
            className="seaport-btn-primary text-xs disabled:opacity-50"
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
        <div className="flex flex-wrap items-center justify-between gap-2">
          <label className="flex items-center gap-2 text-slate-300">
            <input type="checkbox" checked={allowInsecure} onChange={(e) => setAllowInsecure(e.target.checked)} />
            Allow self-signed TLS / Private LAN Portainer endpoint
          </label>
          <button type="submit" className="seaport-btn-primary">{t.portainer.connectBtn}</button>
        </div>
      </form>

      {errorMsg && <div className="rounded-lg border border-rose-500/30 bg-rose-500/10 p-3 text-xs text-rose-200">{errorMsg}</div>}
      {statusMsg && <div className="rounded-lg border border-emerald-500/30 bg-emerald-500/10 p-3 text-xs text-emerald-300">{statusMsg}</div>}

      <div className="grid grid-cols-1 gap-6 lg:grid-cols-2">
        <div className="seaport-card space-y-3 p-5 text-xs">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="font-semibold">Connected Portainer Servers & Stacks</div>
            <div className="flex items-center gap-2">
              <span className="text-slate-400">Target Node:</span>
              <select
                className="seaport-input w-auto py-1"
                value={targetNodeId || activeEndpoint?.node_id || nodesQ.data?.[0]?.id || 'local-node'}
                onChange={(e) => setTargetNodeId(e.target.value)}
              >
                {(nodesQ.data || []).map((n) => (
                  <option key={n.id} value={n.id}>{n.name} ({n.status})</option>
                ))}
                {(nodesQ.data || []).length === 0 && <option value="local-node">local-node</option>}
              </select>
            </div>
          </div>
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
          {stacksQ.isError && (
            <div className="rounded border border-rose-500/30 bg-rose-500/10 p-2.5 text-rose-200">
              {stacksQ.error instanceof Error ? stacksQ.error.message : 'Failed to list Portainer stacks.'}
            </div>
          )}
          <div className="space-y-2">
            {(stacksQ.data || []).map((st) => {
              const typeLabel = st.Type === 1 ? 'Swarm' : st.Type === 3 ? 'Kubernetes' : 'Compose';
              return (
                <div key={st.Id} className="flex items-center justify-between gap-2 rounded-lg border border-slate-800 bg-slate-950/70 p-3">
                  <div>
                    <div className="font-semibold text-slate-200">{st.Name}</div>
                    <div className="text-slate-500">Endpoint #{st.EndpointId} | Type={typeLabel}</div>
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
              );
            })}
            {activeConnId && !stacksQ.isError && (stacksQ.data || []).length === 0 && (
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
              {(auditReport.issues || []).map((iss, i) => (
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
