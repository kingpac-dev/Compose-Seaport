import { Suspense, lazy, useEffect, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { AlertTriangle, Download, Hammer, History, Play, Plus, RefreshCw, Rocket, RotateCw, Save, Shield, Square, Trash2 } from 'lucide-react';
import {
  apiFetch,
  type DeploymentItem,
  type DiscoveredStack,
  type EndpointItem,
  type NodeItem,
  type ResolvedComposeResult,
  type StackFiles,
  type StackItem,
  type StackRevisionItem,
} from '../api/client';
import { VirtualizedLogViewer } from '../components/VirtualizedLogViewer';
import { useI18n } from '../i18n';

const MonacoComposeIDE = lazy(() => import('../components/MonacoComposeIDE'));
const TopologyGraph = lazy(() => import('../components/TopologyGraph'));

interface Props {
  orgId?: string;
  envId: string;
  projectSlug: string;
  activeEndpoint?: EndpointItem | null;
  initialStackId?: string;
}

const DEFAULT_COMPOSE = `services:
  web:
    image: nginx:\${NGINX_TAG:-1.27-alpine}
    restart: unless-stopped
    environment:
      APP_ENV: production
    networks:
      - app_internal
    healthcheck:
      test: ["CMD", "wget", "-qO-", "http://localhost/"]
      interval: 10s
      timeout: 3s
      retries: 3
networks:
  app_internal:
    internal: true
`;

export function StacksPage({ orgId = '', envId, projectSlug, activeEndpoint = null, initialStackId }: Props) {
  const { t } = useI18n();
  const epId = activeEndpoint?.id || '';
  const discoverQS = new URLSearchParams();
  if (orgId) discoverQS.set('org_id', orgId);
  if (epId) discoverQS.set('endpoint_id', epId);

  const stacksQS = new URLSearchParams();
  if (envId) stacksQS.set('env_id', envId);
  if (orgId) stacksQS.set('org_id', orgId);
  const stacksPath = stacksQS.toString() ? `/api/v1/stacks?${stacksQS.toString()}` : '/api/v1/stacks';
  const nodesPath = orgId ? `/api/v1/nodes?org_id=${encodeURIComponent(orgId)}` : '/api/v1/nodes';

  const stacksQ = useQuery({ queryKey: ['stacks', orgId, envId], queryFn: () => apiFetch<StackItem[]>(stacksPath) });
  const discoverQ = useQuery({
    queryKey: ['stacks_discover', orgId, epId],
    queryFn: () => apiFetch<{ discovered_stacks?: DiscoveredStack[] }>(`/api/v1/stacks/discover?${discoverQS.toString()}`),
  });
  const nodesQ = useQuery({ queryKey: ['nodes', orgId], queryFn: () => apiFetch<NodeItem[]>(nodesPath) });

  const [selectedId, setSelectedId] = useState(initialStackId || '');
  const [tab, setTab] = useState<'editor' | 'resolved' | 'topology' | 'logs' | 'deployments' | 'revisions'>('editor');
  const [composeYAML, setComposeYAML] = useState('');
  const [dotEnv, setDotEnv] = useState('');
  const [composeFilename, setComposeFilename] = useState('compose.yaml');
  const [resolved, setResolved] = useState<ResolvedComposeResult | null>(null);
  const [lintFindings, setLintFindings] = useState<Array<{ severity: string; service: string; rule: string; message: string }>>([]);
  const [statusMsg, setStatusMsg] = useState('');
  const [errorMsg, setErrorMsg] = useState('');
  const [readError, setReadError] = useState('');
  const [loadingFiles, setLoadingFiles] = useState(false);

  // Zone 3 Build trigger form
  const [buildTool, setBuildTool] = useState<'dockerfile' | 'railpack' | 'compose'>('dockerfile');
  const [buildTag, setBuildTag] = useState('');
  const [buildPush, setBuildPush] = useState(false);
  const [buildScan, setBuildScan] = useState(true);
  const [buildNodeId, setBuildNodeId] = useState('');

  // Create modal
  const [creating, setCreating] = useState(false);
  const [newName, setNewName] = useState('');
  const [newNodeId, setNewNodeId] = useState('local-node');

  const stacks = stacksQ.data || [];
  const externalStacks = (discoverQ.data?.discovered_stacks || []).filter((d) => !d.managed);
  const activeStack = stacks.find((s) => s.id === selectedId) || stacks[0];

  const [diagReport, setDiagReport] = useState<import('../api/client').DiagnosticsReport | null>(null);
  const [diagLoading, setDiagLoading] = useState(false);

  const deploymentsQ = useQuery({
    queryKey: ['stack_deployments', activeStack?.id],
    queryFn: () => apiFetch<DeploymentItem[]>(`/api/v1/stacks/${encodeURIComponent(activeStack!.id)}/deployments`),
    enabled: !!activeStack?.id && tab === 'deployments',
  });
  const revisionsQ = useQuery({
    queryKey: ['stack_revisions', activeStack?.id],
    queryFn: () => apiFetch<StackRevisionItem[]>(`/api/v1/stacks/${encodeURIComponent(activeStack!.id)}/revisions`),
    enabled: !!activeStack?.id && tab === 'revisions',
  });

  async function handleRestoreRevision(rev: StackRevisionItem) {
    if (!activeStack) return;
    if (!window.confirm(`Restore stack "${activeStack.name}" to revision #${rev.revision_num}? This overwrites compose files on disk cleanly via os.OpenRoot.`)) return;
    setErrorMsg('');
    setStatusMsg('');
    try {
      const res = await apiFetch<{ status: string; restored_num: number; revision_num: number }>(
        `/api/v1/stacks/${encodeURIComponent(activeStack.id)}/revisions/${encodeURIComponent(rev.id)}/restore`,
        { method: 'POST' }
      );
      const data = await apiFetch<{ stack: StackItem; files: StackFiles; read_error?: string }>(
        `/api/v1/stacks/${encodeURIComponent(activeStack.id)}`
      );
      setComposeFilename(data.files?.compose_filename || 'compose.yaml');
      setComposeYAML(data.files?.compose_yaml || '');
      setDotEnv(data.files?.dot_env || '');
      setReadError(data.read_error || '');
      setStatusMsg(`Restored revision #${res.restored_num} (recorded as revision #${res.revision_num}).`);
      void revisionsQ.refetch();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : 'Failed to restore revision');
    }
  }

  useEffect(() => {
    if (!selectedId && stacks.length > 0) {
      setSelectedId(stacks[0].id);
    }
  }, [stacks, selectedId]);

  useEffect(() => {
    if (!activeStack) {
      setComposeYAML('');
      setDotEnv('');
      setReadError('');
      return;
    }
    const ac = new AbortController();
    setLoadingFiles(true);
    setReadError('');
    setErrorMsg('');
    setResolved(null);
    setLintFindings([]);
    setDiagReport(null);
    void (async () => {
      try {
        const data = await apiFetch<{ stack: StackItem; files: StackFiles; read_error?: string }>(
          `/api/v1/stacks/${encodeURIComponent(activeStack.id)}`,
          { signal: ac.signal }
        );
        if (ac.signal.aborted) return;
        setComposeFilename(data.files?.compose_filename || 'compose.yaml');
        setComposeYAML(data.files?.compose_yaml || '');
        setDotEnv(data.files?.dot_env || '');
        setReadError(data.read_error || '');
      } catch (err) {
        if (ac.signal.aborted) return;
        setErrorMsg(err instanceof Error ? err.message : 'Failed to load stack files');
      } finally {
        if (!ac.signal.aborted) setLoadingFiles(false);
      }
    })();
    return () => {
      ac.abort();
    };
  }, [activeStack?.id]);

  async function handleCreate(e: React.FormEvent) {
    e.preventDefault();
    setStatusMsg('');
    setErrorMsg('');
    try {
      const created = await apiFetch<StackItem>('/api/v1/stacks', {
        method: 'POST',
        body: JSON.stringify({
          env_id: envId,
          node_id: newNodeId,
          project_slug: projectSlug || 'default',
          name: newName,
          proxy_driver: 'caddy',
          rollout_strategy: 'zero_downtime',
          files: {
            compose_filename: 'compose.yaml',
            compose_yaml: DEFAULT_COMPOSE,
            dot_env: 'NGINX_TAG=1.27-alpine\n',
          },
        }),
      });
      setCreating(false);
      setNewName('');
      await stacksQ.refetch();
      setSelectedId(created.id);
      setStatusMsg(`Created stack "${created.name}".`);
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : 'Failed to create stack');
    }
  }

  async function handleSave(): Promise<boolean> {
    if (!activeStack || readError || loadingFiles) return false;
    setErrorMsg('');
    try {
      await apiFetch(`/api/v1/stacks/${encodeURIComponent(activeStack.id)}`, {
        method: 'PUT',
        body: JSON.stringify({
          files: {
            compose_filename: composeFilename,
            compose_yaml: composeYAML,
            dot_env: dotEnv,
          },
        }),
      });
      setStatusMsg('Saved to File-First disk root (/opt/stacks) safely via os.OpenRoot.');
      return true;
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : 'Failed to save stack files');
      return false;
    }
  }

  async function handleResolve() {
    if (!activeStack || readError || loadingFiles) return;
    setErrorMsg('');
    try {
      const saved = await handleSave();
      if (!saved) return;
      const res = await apiFetch<ResolvedComposeResult>(`/api/v1/stacks/${encodeURIComponent(activeStack.id)}/resolved`, { method: 'POST' });
      setResolved(res);
      setTab('resolved');
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : 'Failed to resolve compose configuration');
    }
  }

  async function handleLint() {
    setErrorMsg('');
    try {
      const res = await apiFetch<{ findings: typeof lintFindings }>('/api/v1/security/lint', {
        method: 'POST',
        body: JSON.stringify({ compose_yaml: composeYAML }),
      });
      setLintFindings(res.findings || []);
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : 'Security lint failed');
    }
  }

  async function handleSmartDiagnose() {
    if (!activeStack) return;
    setDiagLoading(true);
    setErrorMsg('');
    try {
      const report = await apiFetch<import('../api/client').DiagnosticsReport>('/api/v1/diagnostics/analyze', {
        method: 'POST',
        body: JSON.stringify({
          stack_id: activeStack.id,
          compose_yaml: composeYAML,
        }),
      });
      setDiagReport(report);
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : 'Smart diagnostics failed');
    } finally {
      setDiagLoading(false);
    }
  }

  async function handleAction(action: 'up' | 'down' | 'pull' | 'restart' | 'rollout') {
    if (!activeStack) return;
    setErrorMsg('');
    try {
      const job = await apiFetch<{ id: string }>(`/api/v1/stacks/${encodeURIComponent(activeStack.id)}/action`, {
        method: 'POST',
        body: JSON.stringify({ action }),
      });
      setStatusMsg(`Enqueued ${action} job (${job.id}).`);
      setTab('logs');
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : `Failed to run ${action}`);
    }
  }

  async function handleAdoptOne(ds: DiscoveredStack) {
    setErrorMsg('');
    try {
      const adopted = await apiFetch<StackItem>('/api/v1/stacks/adopt-cli', {
        method: 'POST',
        body: JSON.stringify({
          env_id: envId,
          node_id: activeEndpoint?.node_id || 'local-node',
          endpoint_id: epId,
          project_slug: projectSlug || 'default',
          name: ds.name,
          disk_path: ds.disk_path || '',
          config_files: ds.config_files || '',
          portainer_conn_id: ds.portainer_conn_id || '',
          portainer_stack_id: ds.portainer_stack_id || 0,
        }),
      });
      setStatusMsg(`Adopted "${ds.name}" into /opt/stacks without stopping containers.`);
      await stacksQ.refetch();
      await discoverQ.refetch();
      setSelectedId(adopted.id);
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : `Failed to adopt "${ds.name}"`);
    }
  }

  async function handleAdoptAll() {
    setErrorMsg('');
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
      setStatusMsg(`Adopted ${res.adopted} external stack(s) into File-First (/opt/stacks).`);
      await stacksQ.refetch();
      await discoverQ.refetch();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : 'Failed to adopt all stacks');
    }
  }

  async function handleBuildSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!activeStack) return;
    setErrorMsg('');
    setStatusMsg('');
    try {
      const job = await apiFetch<{ id: string }>(`/api/v1/stacks/${encodeURIComponent(activeStack.id)}/build`, {
        method: 'POST',
        body: JSON.stringify({
          builder: buildTool,
          image_tag: buildTag.trim() || `seaport/${activeStack.name}:latest`,
          push: buildPush,
          scan_after: buildScan,
          build_node_id: buildNodeId,
        }),
      });
      setStatusMsg(`Enqueued ${buildTool} build job (${job.id}).`);
      void deploymentsQ.refetch();
      setTab('logs');
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : 'Failed to trigger build');
    }
  }

  async function handleDelete() {
    if (!activeStack) return;
    if (!window.confirm(`Delete stack "${activeStack.project_slug}/${activeStack.name}"? This removes the managed stack files on disk.`)) {
      return;
    }
    setErrorMsg('');
    try {
      await apiFetch(`/api/v1/stacks/${encodeURIComponent(activeStack.id)}`, { method: 'DELETE' });
      setSelectedId('');
      setStatusMsg(`Deleted stack "${activeStack.name}".`);
      await stacksQ.refetch();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : 'Failed to delete stack');
    }
  }

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h2 className="text-xl font-bold">{t.stacks.title}</h2>
        <button type="button" onClick={() => setCreating(true)} className="seaport-btn-primary">
          <Plus className="h-4 w-4" /> {t.stacks.newStack}
        </button>
      </div>

      {creating && (
        <form onSubmit={handleCreate} className="seaport-card grid grid-cols-1 gap-3 p-4 sm:grid-cols-4">
          <input
            className="seaport-input"
            placeholder="stack-name (lowercase a-z0-9_-)"
            pattern="^[a-z0-9][a-z0-9_-]{0,62}$"
            required
            value={newName}
            onChange={(e) => setNewName(e.target.value)}
          />
          <select className="seaport-input" value={newNodeId} onChange={(e) => setNewNodeId(e.target.value)}>
            {(nodesQ.data || []).map((n) => (
              <option key={n.id} value={n.id}>{n.name} ({n.status})</option>
            ))}
          </select>
          <button type="submit" className="seaport-btn-primary">Create Stack</button>
          <button type="button" onClick={() => setCreating(false)} className="seaport-btn-secondary">Cancel</button>
        </form>
      )}

      <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
        <div className="seaport-card space-y-4 p-3 lg:col-span-3">
          <div>
            <div className="mb-2 text-xs font-semibold uppercase text-slate-400">Managed File-First ({stacks.length})</div>
            <div className="space-y-1.5">
              {stacks.map((st) => (
                <button
                  key={st.id}
                  type="button"
                  onClick={() => setSelectedId(st.id)}
                  className={`w-full rounded-lg border px-3 py-2 text-left text-xs transition ${
                    activeStack?.id === st.id
                      ? 'border-cyan-500/60 bg-cyan-500/10 text-cyan-200'
                      : 'border-slate-800 bg-slate-950/60 text-slate-300 hover:bg-slate-800/60'
                  }`}
                >
                  <div className="flex items-center justify-between font-semibold">
                    <span>{st.name}</span>
                    <span className="rounded bg-slate-800 px-1.5 py-0.5 text-[10px]">{st.status}</span>
                  </div>
                  <div className="mt-1 truncate font-mono text-[10px] text-slate-500">{st.disk_path}</div>
                </button>
              ))}
              {stacks.length === 0 && <div className="p-2 text-xs text-slate-500">No managed stacks yet — adopt from below or create one.</div>}
            </div>
          </div>

          <div className="border-t border-slate-800 pt-3">
            <div className="mb-2 flex items-center justify-between text-xs">
              <span className="font-semibold uppercase text-amber-300">External / Running ({externalStacks.length})</span>
              <div className="flex items-center gap-1.5">
                {externalStacks.length > 0 && (
                  <button type="button" onClick={handleAdoptAll} className="rounded bg-cyan-500 px-2 py-0.5 text-[10px] font-semibold text-slate-950 hover:bg-cyan-400">
                    Adopt All
                  </button>
                )}
                <button type="button" onClick={() => void discoverQ.refetch()} className="text-slate-400 hover:text-slate-200" title="Refresh discovery">
                  <RefreshCw className={`h-3 w-3 ${discoverQ.isFetching ? 'animate-spin' : ''}`} />
                </button>
              </div>
            </div>
            <div className="max-h-72 space-y-1.5 overflow-y-auto">
              {externalStacks.map((ds) => (
                <div key={ds.name} className="flex items-center justify-between gap-2 rounded-lg border border-slate-800/80 bg-slate-950/70 px-2.5 py-2 text-xs">
                  <div className="min-w-0">
                    <div className="truncate font-medium text-slate-200">{ds.name}</div>
                    <div className="text-[10px] text-slate-500">{ds.running_count}/{ds.container_count} • {ds.source}</div>
                  </div>
                  <button
                    type="button"
                    onClick={() => handleAdoptOne(ds)}
                    className="seaport-btn-secondary shrink-0 px-2 py-1 text-[11px] text-cyan-300"
                  >
                    Adopt
                  </button>
                </div>
              ))}
              {externalStacks.length === 0 && <div className="p-1 text-[11px] text-slate-500">All detected stacks are managed.</div>}
            </div>
          </div>
        </div>

        <div className="seaport-card p-4 lg:col-span-9">
          {!activeStack ? (
            <div className="py-12 text-center text-sm text-slate-500">Select or create a stack to open the Web IDE.</div>
          ) : (
            <div className="space-y-4">
              <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-800 pb-3">
                <div>
                  <div className="text-lg font-bold">{activeStack.project_slug}/{activeStack.name}</div>
                  <div className="font-mono text-xs text-slate-500">{activeStack.disk_path}</div>
                </div>
                <div className="flex flex-wrap gap-2">
                  <button
                    type="button"
                    onClick={handleSave}
                    disabled={!!readError || loadingFiles}
                    className="seaport-btn-secondary disabled:cursor-not-allowed disabled:opacity-50"
                  >
                    <Save className="h-3.5 w-3.5" /> {t.stacks.save}
                  </button>
                  <button
                    type="button"
                    onClick={handleResolve}
                    disabled={!!readError || loadingFiles}
                    className="seaport-btn-secondary disabled:cursor-not-allowed disabled:opacity-50"
                  >
                    {t.stacks.resolved}
                  </button>
                  <button type="button" onClick={handleLint} className="seaport-btn-secondary"><Shield className="h-3.5 w-3.5" /> Security Lint</button>
                  <button type="button" onClick={handleSmartDiagnose} disabled={diagLoading} className="seaport-btn-secondary text-cyan-300 disabled:opacity-50">
                    {diagLoading ? 'Analyzing...' : 'Smart Diagnose'}
                  </button>
                  <button type="button" onClick={() => handleAction('pull')} className="seaport-btn-secondary"><Download className="h-3.5 w-3.5" /> {t.stacks.pull}</button>
                  <button type="button" onClick={() => handleAction('restart')} className="seaport-btn-secondary"><RotateCw className="h-3.5 w-3.5" /> Restart</button>
                  <button type="button" onClick={() => handleAction('rollout')} className="seaport-btn-secondary"><Rocket className="h-3.5 w-3.5" /> Rollout</button>
                  <button type="button" onClick={() => handleAction('up')} className="seaport-btn-primary"><Play className="h-3.5 w-3.5" /> {t.stacks.up}</button>
                  <button type="button" onClick={() => handleAction('down')} className="seaport-btn-secondary"><Square className="h-3.5 w-3.5" /> {t.stacks.down}</button>
                  <button type="button" onClick={handleDelete} title={t.stacks.delete} className="seaport-btn-secondary text-rose-300"><Trash2 className="h-3.5 w-3.5" /></button>
                </div>
              </div>

              {errorMsg && <div className="rounded-lg border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-xs text-rose-200">{errorMsg}</div>}
              {readError && (
                <div className="flex items-center gap-2 rounded-lg border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs text-amber-200">
                  <AlertTriangle className="h-4 w-4 shrink-0" />
                  <span>Failed to read stack files on disk ({readError}). Save is disabled to prevent overwriting existing files.</span>
                </div>
              )}
              {statusMsg && <div className="rounded-lg border border-cyan-500/30 bg-cyan-500/10 px-3 py-2 text-xs text-cyan-200">{statusMsg}</div>}

              {lintFindings.length > 0 && (
                <div className="space-y-1.5 rounded-lg border border-amber-500/30 bg-amber-500/10 p-3 text-xs">
                  {lintFindings.map((f, idx) => (
                    <div key={idx} className="flex items-center gap-2 text-amber-200">
                      <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
                      <span className="font-semibold uppercase">[{f.severity}]</span>
                      <span>{f.service}: {f.message}</span>
                    </div>
                  ))}
                </div>
              )}

              {diagReport && (
                <div className="space-y-2 rounded-lg border border-cyan-500/30 bg-slate-950/90 p-3 text-xs">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <span className="font-semibold text-cyan-300">{diagReport.summary}</span>
                    <div className="flex items-center gap-2">
                      <span className="rounded bg-slate-800 px-2 py-0.5 font-mono text-[10px] text-slate-300">engine: {diagReport.engine}</span>
                      <button type="button" onClick={() => setDiagReport(null)} className="text-slate-400 hover:text-slate-200">Dismiss</button>
                    </div>
                  </div>
                  {(diagReport.findings || []).length > 0 && (
                    <div className="space-y-1.5">
                      {diagReport.findings.map((f, idx) => (
                        <div key={idx} className="rounded border border-slate-800 bg-slate-900/70 p-2">
                          <div className="flex items-center gap-2 font-semibold">
                            <span className={`uppercase ${f.severity === 'critical' ? 'text-rose-400' : f.severity === 'warning' ? 'text-amber-300' : 'text-cyan-300'}`}>
                              [{f.severity}]
                            </span>
                            <span className="text-slate-100">{f.title}</span>
                            {f.code && <span className="font-mono text-[10px] text-slate-500">({f.code})</span>}
                          </div>
                          <div className="mt-0.5 text-slate-300">{f.detail}</div>
                          <div className="mt-1 font-mono text-[11px] text-emerald-300">Fix: {f.recommendation}</div>
                        </div>
                      ))}
                    </div>
                  )}
                  {diagReport.llm_analysis && (
                    <pre className="max-h-48 overflow-auto whitespace-pre-wrap rounded border border-indigo-500/30 bg-slate-900 p-2.5 font-sans text-xs text-slate-200">
                      {diagReport.llm_analysis}
                    </pre>
                  )}
                  {diagReport.llm_error && (
                    <div className="text-[11px] text-amber-300">LLM fallback note: {diagReport.llm_error}</div>
                  )}
                </div>
              )}

              <div className="flex flex-wrap gap-2 border-b border-slate-800 pb-2 text-xs">
                {(['editor', 'resolved', 'topology', 'logs', 'deployments', 'revisions'] as const).map((tb) => (
                  <button
                    key={tb}
                    type="button"
                    onClick={() => setTab(tb)}
                    className={`rounded-lg px-3 py-1.5 font-medium ${tab === tb ? 'bg-cyan-500 text-slate-950' : 'bg-slate-800 text-slate-300'}`}
                  >
                    {tb === 'editor'
                      ? 'IDE (.yaml + .env)'
                      : tb === 'resolved'
                      ? t.stacks.resolved
                      : tb === 'topology'
                      ? t.stacks.topology
                      : tb === 'logs'
                      ? t.stacks.logs
                      : tb === 'revisions'
                      ? 'Revisions'
                      : 'Deployments & Builds'}
                  </button>
                ))}
              </div>

              {tab === 'editor' && (
                <Suspense fallback={<div className="rounded-lg border border-slate-800 bg-slate-950 p-6 text-xs text-slate-400">Loading Monaco IDE...</div>}>
                  <div className="grid grid-cols-1 gap-4 xl:grid-cols-3">
                    <div className="xl:col-span-2">
                      <div className="mb-1.5 text-xs font-medium text-slate-400">{composeFilename} (monaco-yaml)</div>
                      <MonacoComposeIDE
                        stackId={activeStack.id}
                        filename={composeFilename}
                        language="yaml"
                        value={composeYAML}
                        readOnly={!!readError || loadingFiles}
                        onChange={setComposeYAML}
                      />
                    </div>
                    <div>
                      <div className="mb-1.5 text-xs font-medium text-slate-400">{t.stacks.dotEnvFile}</div>
                      <MonacoComposeIDE
                        stackId={activeStack.id}
                        filename=".env"
                        language="ini"
                        value={dotEnv}
                        readOnly={!!readError || loadingFiles}
                        onChange={setDotEnv}
                      />
                    </div>
                  </div>
                </Suspense>
              )}

              {tab === 'resolved' && (
                <div className="space-y-4">
                  {!resolved ? (
                    <div className="text-xs text-slate-400">Click "{t.stacks.resolved}" above to inspect interpolated compose YAML, env precedence, and pre-flight warnings.</div>
                  ) : (
                    <>
                      {resolved.pre_flight_issues && resolved.pre_flight_issues.length > 0 && (
                        <div className="rounded-lg border border-amber-500/40 bg-amber-500/10 p-3 text-xs text-amber-200">
                          <div className="mb-1 font-semibold">{t.stacks.preflightWarnings}</div>
                          {resolved.pre_flight_issues.map((i, k) => (
                            <div key={k}>• [{i.severity}] {i.service}.{i.field}: {i.message}</div>
                          ))}
                        </div>
                      )}
                      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
                        <div>
                          <div className="mb-1 text-xs font-semibold text-slate-300">Resolved YAML</div>
                          <pre className="max-h-96 overflow-auto rounded-lg border border-slate-800 bg-slate-950 p-3 font-mono text-xs text-emerald-300">
                            {resolved.resolved_yaml}
                          </pre>
                        </div>
                        <div>
                          <div className="mb-1 text-xs font-semibold text-slate-300">{t.stacks.envPrecedence}</div>
                          <div className="max-h-96 overflow-auto rounded-lg border border-slate-800 bg-slate-950 p-2 text-xs">
                            {(resolved.env_precedence || []).map((ep, idx) => (
                              <div key={idx} className="flex items-center justify-between border-b border-slate-900 py-1.5 font-mono">
                                <span className="text-cyan-300">{ep.service}.{ep.key}</span>
                                <span className="text-slate-300">{ep.value}</span>
                                <span className="rounded bg-slate-800 px-1.5 py-0.5 text-[10px] text-slate-400">
                                  {ep.source}{ep.overridden ? ' (overrides .env)' : ''}
                                </span>
                              </div>
                            ))}
                          </div>
                        </div>
                      </div>
                    </>
                  )}
                </div>
              )}

              {tab === 'topology' && (
                <Suspense fallback={<div className="rounded-lg border border-slate-800 bg-slate-950 p-6 text-xs text-slate-400">Loading topology viewer...</div>}>
                  <div>
                    <TopologyGraph graph={resolved?.topology || { nodes: [], edges: [] }} />
                    {!resolved && <div className="mt-2 text-xs text-slate-400">Run "{t.stacks.resolved}" first to populate the live ELK topology layout.</div>}
                  </div>
                </Suspense>
              )}

              {tab === 'logs' && <VirtualizedLogViewer ssePath={`/api/v1/stacks/${activeStack.id}/logs`} />}

              {tab === 'deployments' && (
                <div className="space-y-4 text-xs">
                  <form onSubmit={handleBuildSubmit} className="space-y-3 rounded-lg border border-slate-800 bg-slate-950/70 p-4">
                    <div className="flex items-center gap-2 font-semibold text-slate-100">
                      <Hammer className="h-4 w-4 text-cyan-400" /> Trigger Image Build (Zone 3 Build Agent / BuildKit)
                    </div>
                    <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
                      <select className="seaport-input" value={buildTool} onChange={(e) => setBuildTool(e.target.value as 'dockerfile' | 'railpack' | 'compose')}>
                        <option value="dockerfile">Dockerfile (buildx)</option>
                        <option value="railpack">Railpack</option>
                        <option value="compose">Compose Build</option>
                      </select>
                      <input
                        className="seaport-input font-mono"
                        placeholder={`seaport/${activeStack.name}:latest`}
                        value={buildTag}
                        onChange={(e) => setBuildTag(e.target.value)}
                      />
                      <select className="seaport-input" value={buildNodeId} onChange={(e) => setBuildNodeId(e.target.value)}>
                        <option value="">Auto-select Zone 3 Build / Stack Node</option>
                        {(nodesQ.data || []).map((n) => (
                          <option key={n.id} value={n.id}>{n.name} [{n.role}] ({n.status})</option>
                        ))}
                      </select>
                    </div>
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex items-center gap-4 text-slate-300">
                        <label className="flex items-center gap-1.5">
                          <input type="checkbox" checked={buildPush} onChange={(e) => setBuildPush(e.target.checked)} />
                          Push to registry
                        </label>
                        <label className="flex items-center gap-1.5">
                          <input type="checkbox" checked={buildScan} onChange={(e) => setBuildScan(e.target.checked)} />
                          Trivy / Grype CVE Scan after build
                        </label>
                      </div>
                      <button type="submit" className="seaport-btn-primary">
                        <Hammer className="h-3.5 w-3.5" /> Start Build
                      </button>
                    </div>
                  </form>

                  <div className="space-y-2">
                    <div className="flex items-center justify-between">
                      <span className="font-semibold uppercase text-slate-400">Deployment & Build History</span>
                      <button type="button" onClick={() => void deploymentsQ.refetch()} className="seaport-btn-secondary py-1 text-[11px]">
                        <RefreshCw className={`h-3 w-3 ${deploymentsQ.isFetching ? 'animate-spin' : ''}`} /> Refresh
                      </button>
                    </div>
                    {(deploymentsQ.data || []).map((dep) => (
                      <div key={dep.id} className="space-y-2 rounded-lg border border-slate-800 bg-slate-950/70 p-3">
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <div className="flex items-center gap-2 font-mono">
                            <span className={`rounded px-1.5 py-0.5 text-[10px] font-semibold ${
                              dep.status === 'completed'
                                ? 'bg-emerald-500/15 text-emerald-300'
                                : dep.status === 'failed'
                                ? 'bg-rose-500/15 text-rose-300'
                                : 'bg-cyan-500/15 text-cyan-300'
                            }`}>{dep.status}</span>
                            <span className="font-semibold text-slate-200">{dep.trigger_type}</span>
                            {dep.commit_sha && <span className="text-slate-400">@{dep.commit_sha.slice(0, 7)}</span>}
                          </div>
                          <span className="text-slate-500">{dep.created_at ? new Date(dep.created_at).toLocaleString() : '-'}</span>
                        </div>
                        {dep.logs_text && (
                          <pre className="max-h-40 overflow-auto rounded border border-slate-800 bg-slate-950 p-2 font-mono text-[11px] text-slate-300">
                            {dep.logs_text}
                          </pre>
                        )}
                      </div>
                    ))}
                    {(deploymentsQ.data || []).length === 0 && (
                      <div className="text-slate-500">No deployments or builds recorded for this stack yet.</div>
                    )}
                  </div>
                </div>
              )}

              {tab === 'revisions' && (
                <div className="space-y-3 text-xs">
                  <div className="flex items-center justify-between">
                    <span className="flex items-center gap-1.5 font-semibold uppercase text-slate-400">
                      <History className="h-3.5 w-3.5 text-cyan-400" /> Stack Compose Revision History (.env encrypted in Vault)
                    </span>
                    <button type="button" onClick={() => void revisionsQ.refetch()} className="seaport-btn-secondary py-1 text-[11px]">
                      <RefreshCw className={`h-3 w-3 ${revisionsQ.isFetching ? 'animate-spin' : ''}`} /> Refresh
                    </button>
                  </div>
                  {(revisionsQ.data || []).map((rev) => (
                    <div key={rev.id} className="space-y-2 rounded-lg border border-slate-800 bg-slate-950/70 p-3">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="rounded bg-cyan-500/20 px-2 py-0.5 font-mono font-bold text-cyan-300">#{rev.revision_num}</span>
                          <span className="font-semibold text-slate-200">{rev.message || 'Saved revision'}</span>
                          <span className="text-slate-400">by {rev.actor_email || 'system'}</span>
                          {rev.has_dot_env && (
                            <span className="rounded bg-emerald-500/15 px-1.5 py-0.5 text-[10px] text-emerald-300">Encrypted .env</span>
                          )}
                        </div>
                        <div className="flex items-center gap-2">
                          <span className="text-slate-500">{rev.created_at ? new Date(rev.created_at).toLocaleString() : '-'}</span>
                          <button
                            type="button"
                            onClick={() => handleRestoreRevision(rev)}
                            className="seaport-btn-secondary py-1 text-[11px] text-amber-300"
                          >
                            Restore Revision
                          </button>
                        </div>
                      </div>
                      <details className="rounded border border-slate-800/80 bg-slate-900/60 p-2">
                        <summary className="cursor-pointer font-mono text-[11px] text-slate-400">Preview {rev.compose_filename}</summary>
                        <pre className="mt-2 max-h-48 overflow-auto font-mono text-[11px] text-emerald-300">{rev.compose_yaml}</pre>
                      </details>
                    </div>
                  ))}
                  {(revisionsQ.data || []).length === 0 && (
                    <div className="text-slate-500">No revisions recorded yet — save the stack to create revision #1.</div>
                  )}
                </div>
              )}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
