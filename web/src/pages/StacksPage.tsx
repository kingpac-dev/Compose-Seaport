import { useEffect, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { AlertTriangle, Play, Plus, Save, Shield, Square, Trash2 } from 'lucide-react';
import { apiFetch, type NodeItem, type ResolvedComposeResult, type StackFiles, type StackItem } from '../api/client';
import { MonacoComposeIDE } from '../components/MonacoComposeIDE';
import { TopologyGraph } from '../components/TopologyGraph';
import { VirtualizedLogViewer } from '../components/VirtualizedLogViewer';
import { useI18n } from '../i18n';

interface Props {
  envId: string;
  projectSlug: string;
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

export function StacksPage({ envId, projectSlug, initialStackId }: Props) {
  const { t } = useI18n();
  const stacksQ = useQuery({ queryKey: ['stacks'], queryFn: () => apiFetch<StackItem[]>('/api/v1/stacks') });
  const nodesQ = useQuery({ queryKey: ['nodes'], queryFn: () => apiFetch<NodeItem[]>('/api/v1/nodes') });

  const [selectedId, setSelectedId] = useState(initialStackId || '');
  const [tab, setTab] = useState<'editor' | 'resolved' | 'topology' | 'logs'>('editor');
  const [composeYAML, setComposeYAML] = useState('');
  const [dotEnv, setDotEnv] = useState('');
  const [composeFilename, setComposeFilename] = useState('compose.yaml');
  const [resolved, setResolved] = useState<ResolvedComposeResult | null>(null);
  const [lintFindings, setLintFindings] = useState<Array<{ severity: string; service: string; rule: string; message: string }>>([]);
  const [statusMsg, setStatusMsg] = useState('');

  // Create modal
  const [creating, setCreating] = useState(false);
  const [newName, setNewName] = useState('');
  const [newNodeId, setNewNodeId] = useState('local-node');

  const stacks = stacksQ.data || [];
  const activeStack = stacks.find((s) => s.id === selectedId) || stacks[0];

  useEffect(() => {
    if (!selectedId && stacks.length > 0) {
      setSelectedId(stacks[0].id);
    }
  }, [stacks, selectedId]);

  useEffect(() => {
    if (!activeStack) return;
    void (async () => {
      try {
        const data = await apiFetch<{ stack: StackItem; files: StackFiles }>(`/api/v1/stacks/${activeStack.id}`);
        setComposeFilename(data.files.compose_filename || 'compose.yaml');
        setComposeYAML(data.files.compose_yaml || '');
        setDotEnv(data.files.dot_env || '');
        setResolved(null);
        setLintFindings([]);
      } catch {
        // ignore transient read error
      }
    })();
  }, [activeStack?.id]);

  async function handleCreate(e: React.FormEvent) {
    e.preventDefault();
    setStatusMsg('');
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
  }

  async function handleSave() {
    if (!activeStack) return;
    await apiFetch(`/api/v1/stacks/${activeStack.id}`, {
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
  }

  async function handleResolve() {
    if (!activeStack) return;
    await handleSave();
    const res = await apiFetch<ResolvedComposeResult>(`/api/v1/stacks/${activeStack.id}/resolved`, { method: 'POST' });
    setResolved(res);
    setTab('resolved');
  }

  async function handleLint() {
    const res = await apiFetch<{ findings: typeof lintFindings }>('/api/v1/security/lint', {
      method: 'POST',
      body: JSON.stringify({ compose_yaml: composeYAML }),
    });
    setLintFindings(res.findings || []);
  }

  async function handleAction(action: 'up' | 'down' | 'pull') {
    if (!activeStack) return;
    const job = await apiFetch<{ id: string }>(`/api/v1/stacks/${activeStack.id}/action`, {
      method: 'POST',
      body: JSON.stringify({ action }),
    });
    setStatusMsg(`Enqueued ${action} job (${job.id}).`);
    setTab('logs');
  }

  async function handleDelete() {
    if (!activeStack) return;
    await apiFetch(`/api/v1/stacks/${activeStack.id}`, { method: 'DELETE' });
    setSelectedId('');
    await stacksQ.refetch();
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
        <div className="seaport-card p-3 lg:col-span-3">
          <div className="mb-2 text-xs font-semibold uppercase text-slate-400">Stacks ({stacks.length})</div>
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
            {stacks.length === 0 && <div className="p-2 text-xs text-slate-500">Create a File-First stack or deploy a Template.</div>}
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
                  <button type="button" onClick={handleSave} className="seaport-btn-secondary"><Save className="h-3.5 w-3.5" /> {t.stacks.save}</button>
                  <button type="button" onClick={handleResolve} className="seaport-btn-secondary">{t.stacks.resolved}</button>
                  <button type="button" onClick={handleLint} className="seaport-btn-secondary"><Shield className="h-3.5 w-3.5" /> Security Lint</button>
                  <button type="button" onClick={() => handleAction('up')} className="seaport-btn-primary"><Play className="h-3.5 w-3.5" /> {t.stacks.up}</button>
                  <button type="button" onClick={() => handleAction('down')} className="seaport-btn-secondary"><Square className="h-3.5 w-3.5" /> {t.stacks.down}</button>
                  <button type="button" onClick={handleDelete} className="seaport-btn-secondary text-rose-300"><Trash2 className="h-3.5 w-3.5" /></button>
                </div>
              </div>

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

              <div className="flex gap-2 border-b border-slate-800 pb-2 text-xs">
                {(['editor', 'resolved', 'topology', 'logs'] as const).map((tb) => (
                  <button
                    key={tb}
                    type="button"
                    onClick={() => setTab(tb)}
                    className={`rounded-lg px-3 py-1.5 font-medium ${tab === tb ? 'bg-cyan-500 text-slate-950' : 'bg-slate-800 text-slate-300'}`}
                  >
                    {tb === 'editor' ? 'IDE (.yaml + .env)' : tb === 'resolved' ? t.stacks.resolved : tb === 'topology' ? t.stacks.topology : t.stacks.logs}
                  </button>
                ))}
              </div>

              {tab === 'editor' && (
                <div className="grid grid-cols-1 gap-4 xl:grid-cols-3">
                  <div className="xl:col-span-2">
                    <div className="mb-1.5 text-xs font-medium text-slate-400">{composeFilename} (monaco-yaml)</div>
                    <MonacoComposeIDE
                      stackId={activeStack.id}
                      filename={composeFilename}
                      language="yaml"
                      value={composeYAML}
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
                      onChange={setDotEnv}
                    />
                  </div>
                </div>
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
                <div>
                  <TopologyGraph graph={resolved?.topology || { nodes: [], edges: [] }} />
                  {!resolved && <div className="mt-2 text-xs text-slate-400">Run "{t.stacks.resolved}" first to populate the live ELK topology layout.</div>}
                </div>
              )}

              {tab === 'logs' && <VirtualizedLogViewer ssePath={`/api/v1/stacks/${activeStack.id}/logs`} />}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
