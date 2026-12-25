import { Suspense, lazy, useEffect, useMemo, useRef, useState } from 'react';
import { Check, Copy, FileCode2, FileText, GitBranch, Info, KeyRound, Loader2, Lock, Plus, ShieldCheck, Trash2, UploadCloud, Users, X } from 'lucide-react';
import { apiFetch, type NodeItem, type StackItem, type TemplateItem } from '../api/client';
import { EditorSkeleton } from './Skeleton';
import { useToast } from './ToastProvider';
import { useI18n } from '../i18n';

const MonacoComposeIDE = lazy(() => import('./MonacoComposeIDE'));

export type BuildMethod = 'web_editor' | 'upload' | 'git_repository' | 'custom_template';

export interface StackBuildConfig {
  stack_id: string;
  /** 'pr_preview' marks a stack created by Compose Seaport for a pull request; it cannot be chosen in this panel. */
  build_method: BuildMethod | 'pr_preview';
  repo_url?: string;
  reference?: string;
  compose_path?: string;
  additional_paths?: string[];
  auth_enabled: boolean;
  auth_username?: string;
  has_auth_password: boolean;
  skip_tls_verify: boolean;
  gitops_updates: boolean;
  last_commit_sha?: string;
  access_mode: 'administrators' | 'restricted';
  updated_at: number;
}

interface Props {
  envId: string;
  projectSlug: string;
  orgId?: string;
  nodes: NodeItem[];
  defaultNodeId: string;
  onCancel: () => void;
  onCreated: (stack: StackItem, jobId?: string, deployError?: string) => void;
}

interface EnvPair {
  key: string;
  value: string;
}

const NAME_RE = /^[a-z0-9][a-z0-9_-]{0,62}$/;

const STARTERS: Record<string, string> = {
  Nginx: `services:
  web:
    image: nginx:\${NGINX_TAG:-1.27-alpine}
    restart: unless-stopped
    ports:
      - "8080:80"
`,
  'Web + Postgres': `services:
  app:
    image: ghcr.io/example/app:\${APP_TAG:-latest}
    restart: unless-stopped
    environment:
      DATABASE_URL: postgres://app:\${DB_PASSWORD}@db:5432/app
    depends_on:
      - db
  db:
    image: postgres:17-alpine
    restart: unless-stopped
    environment:
      POSTGRES_USER: app
      POSTGRES_PASSWORD: \${DB_PASSWORD}
      POSTGRES_DB: app
    volumes:
      - db_data:/var/lib/postgresql/data
volumes:
  db_data:
`,
  Redis: `services:
  redis:
    image: redis:7-alpine
    restart: unless-stopped
    command: ["redis-server", "--appendonly", "yes"]
    volumes:
      - redis_data:/data
volumes:
  redis_data:
`,
};

export function parseDotEnvText(raw: string): EnvPair[] {
  const out: EnvPair[] = [];
  const lines = raw.split(/\r?\n/);
  const closes = (s: string, q: string) => (q === '"' ? /^(?:[^"\\]|\\.)*"/ : /^[^']*'/).test(s);
  for (let i = 0; i < lines.length; i++) {
    const trimmed = lines[i].trim();
    if (!trimmed || trimmed.startsWith('#')) continue;
    const idx = trimmed.indexOf('=');
    if (idx <= 0) continue;
    let value = trimmed.slice(idx + 1).trim();
    const q = value[0];
    if ((q === '"' || q === "'") && !closes(value.slice(1), q)) {
      // Quoted multi-line value (e.g. a PEM key): consume lines up to the closing quote.
      const end = lines.findIndex((l, j) => j > i && closes(l, q));
      if (end > i) {
        value = [value, ...lines.slice(i + 1, end + 1)].join('\n');
        i = end;
      }
    }
    out.push({ key: trimmed.slice(0, idx).trim(), value });
  }
  return out;
}

export function formatDotEnvPairs(pairs: EnvPair[]): string {
  const lines = pairs.filter((p) => p.key.trim()).map((p) => `${p.key.trim()}=${p.value}`);
  return lines.length ? lines.join('\n') + '\n' : '';
}

function Toggle({ checked, onChange, label, id }: { checked: boolean; onChange: (v: boolean) => void; label: string; id: string }) {
  return (
    <label htmlFor={id} className="inline-flex cursor-pointer items-center gap-3 text-xs text-slate-300">
      <span className="min-w-[10rem]">{label}</span>
      <button
        id={id}
        type="button"
        role="switch"
        aria-checked={checked}
        onClick={() => onChange(!checked)}
        className={`relative h-5 w-9 rounded-full transition-colors ${checked ? 'bg-cyan-500' : 'bg-slate-700'}`}
      >
        <span className={`absolute left-0 top-0.5 h-4 w-4 rounded-full bg-white shadow transition-transform ${checked ? 'translate-x-4' : 'translate-x-0.5'}`} />
      </button>
    </label>
  );
}

function SectionTitle({ children }: { children: React.ReactNode }) {
  return <h3 className="mb-2 text-sm font-semibold text-slate-100">{children}</h3>;
}

export default function CreateStackPanel({ envId, projectSlug, orgId, nodes, defaultNodeId, onCancel, onCreated }: Props) {
  const { t } = useI18n();
  const c = t.createStack;
  const toast = useToast();

  const [name, setName] = useState('');
  const [nodeId, setNodeId] = useState(defaultNodeId || 'local-node');
  const [deployNow, setDeployNow] = useState(true);
  const [method, setMethod] = useState<BuildMethod>('web_editor');
  const [submitting, setSubmitting] = useState(false);
  const [touched, setTouched] = useState(false);

  // Web editor
  const [editorYAML, setEditorYAML] = useState(STARTERS.Nginx);
  const [copied, setCopied] = useState(false);

  // Upload
  const [uploadName, setUploadName] = useState('');
  const [uploadSize, setUploadSize] = useState(0);
  const [uploadYAML, setUploadYAML] = useState('');
  const [dragOver, setDragOver] = useState(false);
  const uploadInputRef = useRef<HTMLInputElement | null>(null);

  // Git
  const [authEnabled, setAuthEnabled] = useState(false);
  const [authUser, setAuthUser] = useState('');
  const [authPass, setAuthPass] = useState('');
  const [repoURL, setRepoURL] = useState('');
  const [skipTLS, setSkipTLS] = useState(false);
  const [reference, setReference] = useState('refs/heads/main');
  const [composePath, setComposePath] = useState('docker-compose.yml');
  const [additionalPaths, setAdditionalPaths] = useState<string[]>([]);
  const [gitopsUpdates, setGitopsUpdates] = useState(false);
  const [webhookSecret, setWebhookSecret] = useState('');

  // Templates
  const [tplSource, setTplSource] = useState<'custom' | 'builtin'>('custom');
  const [customTpls, setCustomTpls] = useState<TemplateItem[] | null>(null);
  const [builtinTpls, setBuiltinTpls] = useState<TemplateItem[] | null>(null);
  const [tplId, setTplId] = useState('');
  const [tplValues, setTplValues] = useState<Record<string, string>>({});

  // Env
  const [envMode, setEnvMode] = useState<'simple' | 'advanced'>('simple');
  const [envPairs, setEnvPairs] = useState<EnvPair[]>([]);
  const [envText, setEnvText] = useState('');
  const envFileRef = useRef<HTMLInputElement | null>(null);

  // Access control
  const [accessEnabled, setAccessEnabled] = useState(true);
  const [accessMode, setAccessMode] = useState<'administrators' | 'restricted'>('restricted');

  useEffect(() => {
    if (!nodes.length) return;
    if (!nodes.some((n) => n.id === nodeId)) setNodeId(defaultNodeId || nodes[0].id);
  }, [nodes, nodeId, defaultNodeId]);

  useEffect(() => {
    if (method !== 'custom_template' || (customTpls && builtinTpls)) return;
    const ac = new AbortController();
    void (async () => {
      try {
        const [custom, builtin] = await Promise.all([
          apiFetch<TemplateItem[]>(orgId ? `/api/v1/templates/custom?org_id=${encodeURIComponent(orgId)}` : '/api/v1/templates/custom', { signal: ac.signal }).catch(() => []),
          apiFetch<TemplateItem[]>('/api/v1/templates', { signal: ac.signal }).catch(() => []),
        ]);
        if (ac.signal.aborted) return;
        setCustomTpls(custom || []);
        setBuiltinTpls(builtin || []);
        if (!(custom || []).length && (builtin || []).length) setTplSource('builtin');
      } catch {
        /* handled above */
      }
    })();
    return () => ac.abort();
  }, [method, orgId, customTpls, builtinTpls]);

  const tplList = (tplSource === 'custom' ? customTpls : builtinTpls) || [];
  const selectedTpl = useMemo(
    () => [...(customTpls || []), ...(builtinTpls || [])].find((x) => x.id === tplId) || null,
    [customTpls, builtinTpls, tplId]
  );

  useEffect(() => {
    if (!selectedTpl) return;
    const next: Record<string, string> = {};
    for (const v of selectedTpl.variables || []) next[v.name] = v.default || '';
    setTplValues(next);
  }, [selectedTpl]);

  const tplPreview = useMemo(() => {
    if (!selectedTpl) return '';
    return selectedTpl.compose_yaml.replace(/\$\{([A-Za-z_][A-Za-z0-9_]*)\}/g, (m, k: string) => (k in tplValues && tplValues[k] !== '' ? tplValues[k] : m));
  }, [selectedTpl, tplValues]);

  const dotEnv = envMode === 'advanced' ? envText : formatDotEnvPairs(envPairs);

  function switchEnvMode(next: 'simple' | 'advanced') {
    if (next === envMode) return;
    if (next === 'advanced') setEnvText(formatDotEnvPairs(envPairs));
    else setEnvPairs(parseDotEnvText(envText));
    setEnvMode(next);
  }

  function readTextFile(file: File, onText: (txt: string) => void) {
    if (file.size > 4 * 1024 * 1024) {
      toast.error('File exceeds 4 MiB limit');
      return;
    }
    const reader = new FileReader();
    reader.onload = () => onText(String(reader.result || ''));
    reader.onerror = () => toast.error('Failed to read file');
    reader.readAsText(file);
  }

  function handleComposeFile(file: File | undefined) {
    if (!file) return;
    if (!/\.ya?ml$/i.test(file.name)) {
      toast.error('Only .yml / .yaml files are accepted');
      return;
    }
    readTextFile(file, (txt) => {
      setUploadName(file.name);
      setUploadSize(file.size);
      setUploadYAML(txt);
    });
  }

  function handleEnvFile(file: File | undefined) {
    if (!file) return;
    readTextFile(file, (txt) => {
      const loaded = parseDotEnvText(txt);
      if (envMode === 'advanced') {
        setEnvText(envText.trim() ? `${envText.replace(/\s*$/, '')}\n${txt}` : txt);
      } else {
        const merged = new Map(envPairs.map((p) => [p.key, p.value] as const));
        for (const p of loaded) merged.set(p.key, p.value);
        setEnvPairs(Array.from(merged, ([key, value]) => ({ key, value })));
      }
      toast.success(`Loaded ${loaded.length} variable(s) from ${file.name}`);
    });
  }

  async function copyEditor() {
    try {
      await navigator.clipboard.writeText(editorYAML);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    } catch {
      toast.error('Clipboard unavailable');
    }
  }

  const nameValid = NAME_RE.test(name);
  const repoErr = !repoURL.trim() ? c.repoUrlRequired : !/^https?:\/\//i.test(repoURL.trim()) ? c.repoUrlInvalid : '';

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setTouched(true);
    if (!nameValid) return;
    const effectiveAccess = accessEnabled ? accessMode : 'restricted';
    const base = {
      env_id: envId,
      node_id: nodeId,
      project_slug: projectSlug || 'default',
      deploy_now: deployNow,
      access_mode: effectiveAccess,
      create_only: true,
    };
    let path = '/api/v1/stacks';
    let body: Record<string, unknown>;
    if (method === 'custom_template') {
      if (!selectedTpl) {
        toast.error(c.templateRequired);
        return;
      }
      path = '/api/v1/templates/deploy';
      body = {
        ...base,
        stack_name: name,
        template_id: selectedTpl.id,
        values: tplValues,
        dot_env_override: dotEnv,
      };
    } else if (method === 'git_repository') {
      if (repoErr) return;
      body = {
        ...base,
        name,
        build_method: method,
        proxy_driver: 'caddy',
        rollout_strategy: 'zero_downtime',
        files: { compose_filename: '', compose_yaml: '', dot_env: dotEnv },
        git: {
          repo_url: repoURL.trim(),
          reference: reference.trim(),
          compose_path: composePath.trim(),
          additional_paths: additionalPaths.map((p) => p.trim()).filter(Boolean),
          auth_enabled: authEnabled,
          auth_username: authEnabled ? authUser.trim() : '',
          auth_password: authEnabled ? authPass : '',
          skip_tls_verify: skipTLS,
          gitops_updates: gitopsUpdates,
          webhook_secret: gitopsUpdates ? webhookSecret : '',
        },
      };
    } else {
      const yaml = method === 'upload' ? uploadYAML : editorYAML;
      if (!yaml.trim()) {
        toast.error(c.composeRequired);
        return;
      }
      body = {
        ...base,
        name,
        build_method: method,
        proxy_driver: 'caddy',
        rollout_strategy: 'zero_downtime',
        files: {
          compose_filename: method === 'upload' && /^(docker-)?compose\.ya?ml$/i.test(uploadName) ? uploadName.toLowerCase() : 'compose.yaml',
          compose_yaml: yaml,
          dot_env: dotEnv,
        },
      };
    }
    setSubmitting(true);
    try {
      const created = await apiFetch<StackItem & { job_id?: string; deploy_error?: string }>(path, { method: 'POST', body: JSON.stringify(body) });
      setAuthPass('');
      setWebhookSecret('');
      onCreated(created, created.job_id, created.deploy_error);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to create stack');
    } finally {
      setSubmitting(false);
    }
  }

  const methods: Array<{ id: BuildMethod; label: string; desc: string; icon: React.ReactNode }> = [
    { id: 'web_editor', label: c.methodWebEditor, desc: c.methodWebEditorDesc, icon: <FileCode2 className="h-5 w-5" /> },
    { id: 'upload', label: c.methodUpload, desc: c.methodUploadDesc, icon: <UploadCloud className="h-5 w-5" /> },
    { id: 'git_repository', label: c.methodRepository, desc: c.methodRepositoryDesc, icon: <GitBranch className="h-5 w-5" /> },
    { id: 'custom_template', label: c.methodTemplate, desc: c.methodTemplateDesc, icon: <FileText className="h-5 w-5" /> },
  ];

  const labelCls = 'mb-1 block text-[11px] font-medium uppercase tracking-wide text-slate-400';

  return (
    <form onSubmit={submit} className="seaport-card space-y-6 border border-cyan-500/30 p-5" aria-label={c.title}>
      <div className="flex items-start justify-between gap-4">
        <div>
          <h2 className="text-lg font-bold text-slate-50">{c.title}</h2>
          <p className="mt-0.5 text-xs text-slate-400">{c.subtitle}</p>
        </div>
        <button type="button" onClick={onCancel} className="rounded-md p-1 text-slate-400 hover:bg-slate-800 hover:text-slate-100" aria-label={c.cancel}>
          <X className="h-5 w-5" />
        </button>
      </div>

      {/* Metadata */}
      <div className="grid grid-cols-1 gap-4 md:grid-cols-3">
        <div>
          <label htmlFor="cs-name" className={labelCls}>{c.name} *</label>
          <input
            id="cs-name"
            className={`seaport-input w-full ${touched && !nameValid ? 'border-rose-500' : ''}`}
            placeholder={c.namePlaceholder}
            value={name}
            autoFocus
            onChange={(e) => setName(e.target.value)}
            onBlur={() => setTouched(true)}
          />
          <p className={`mt-1 text-[11px] ${touched && !nameValid ? 'text-rose-400' : 'text-slate-500'}`}>{c.nameHint}</p>
        </div>
        <div>
          <label htmlFor="cs-node" className={labelCls}>{c.targetNode}</label>
          <select id="cs-node" className="seaport-input w-full" value={nodeId} onChange={(e) => setNodeId(e.target.value)}>
            {nodes.map((n) => (
              <option key={n.id} value={n.id} disabled={n.status === 'maintenance'}>{n.name} ({n.status})</option>
            ))}
          </select>
        </div>
        <div className="flex items-end pb-2">
          <Toggle id="cs-deploy-now" checked={deployNow} onChange={setDeployNow} label={c.deployNow} />
        </div>
      </div>

      {/* Build method */}
      <div>
        <SectionTitle>{c.buildMethod}</SectionTitle>
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 xl:grid-cols-4" role="radiogroup" aria-label={c.buildMethod}>
          {methods.map((m) => {
            const active = method === m.id;
            return (
              <button
                key={m.id}
                type="button"
                role="radio"
                aria-checked={active}
                onClick={() => setMethod(m.id)}
                className={`relative flex items-center gap-3 rounded-xl border p-4 text-left transition ${
                  active ? 'border-cyan-400 bg-cyan-500/10 ring-1 ring-cyan-400/60' : 'border-slate-800 bg-slate-900/60 hover:border-slate-600'
                }`}
              >
                <span className={`flex h-10 w-10 shrink-0 items-center justify-center rounded-lg ${active ? 'bg-cyan-500/20 text-cyan-300' : 'bg-slate-800 text-slate-300'} ${m.id === 'git_repository' && !active ? 'text-orange-400' : ''}`}>
                  {m.icon}
                </span>
                <span className="min-w-0">
                  <span className="block text-sm font-semibold text-slate-100">{m.label}</span>
                  <span className="block truncate text-[11px] text-slate-400">{m.desc}</span>
                </span>
                <span className={`absolute right-3 top-3 flex h-4 w-4 items-center justify-center rounded-full border ${active ? 'border-cyan-400 bg-cyan-500 text-slate-950' : 'border-slate-600'}`}>
                  {active && <Check className="h-3 w-3" />}
                </span>
              </button>
            );
          })}
        </div>
      </div>

      {/* Method content */}
      {method === 'web_editor' && (
        <div className="space-y-2">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <SectionTitle>{c.methodWebEditor}</SectionTitle>
            <div className="flex flex-wrap items-center gap-2 text-[11px] text-slate-400">
              <span>{c.starters}:</span>
              {Object.keys(STARTERS).map((k) => (
                <button key={k} type="button" onClick={() => setEditorYAML(STARTERS[k])} className="rounded-full border border-slate-700 px-2 py-0.5 hover:border-cyan-500 hover:text-cyan-200">
                  {k}
                </button>
              ))}
              <button type="button" onClick={() => void copyEditor()} className="inline-flex items-center gap-1 rounded-md border border-slate-700 px-2 py-0.5 hover:border-cyan-500">
                {copied ? <Check className="h-3 w-3" /> : <Copy className="h-3 w-3" />} {copied ? c.copied : c.copy}
              </button>
              <span className="text-slate-500">{c.searchHint}</span>
            </div>
          </div>
          <p className="text-xs text-slate-400">{c.webEditorHint}</p>
          <Suspense fallback={<EditorSkeleton />}>
            <MonacoComposeIDE stackId="create-stack-draft" filename="compose.yaml" language="yaml" value={editorYAML} height="340px" onChange={setEditorYAML} />
          </Suspense>
        </div>
      )}

      {method === 'upload' && (
        <div className="space-y-3">
          <SectionTitle>{c.methodUpload}</SectionTitle>
          <p className="text-xs text-slate-400">{c.uploadHint}</p>
          <div
            onDragOver={(e) => {
              e.preventDefault();
              setDragOver(true);
            }}
            onDragLeave={() => setDragOver(false)}
            onDrop={(e) => {
              e.preventDefault();
              setDragOver(false);
              handleComposeFile(e.dataTransfer.files?.[0]);
            }}
            className={`flex flex-col items-center justify-center gap-2 rounded-xl border-2 border-dashed p-6 text-xs ${dragOver ? 'border-cyan-400 bg-cyan-500/10' : 'border-slate-700 bg-slate-900/40'}`}
          >
            <UploadCloud className="h-7 w-7 text-cyan-300" />
            <button type="button" className="seaport-btn-secondary" onClick={() => uploadInputRef.current?.click()}>
              {c.selectFile}
            </button>
            <span className="text-slate-500">{c.dropHere}</span>
            <input ref={uploadInputRef} type="file" accept=".yml,.yaml" className="hidden" onChange={(e) => { handleComposeFile(e.target.files?.[0]); e.target.value = ''; }} />
          </div>
          {uploadName && (
            <div className="space-y-2">
              <div className="flex items-center justify-between rounded-lg border border-slate-800 bg-slate-900/60 px-3 py-2 text-xs">
                <span className="font-mono text-cyan-200">{uploadName} <span className="text-slate-500">({(uploadSize / 1024).toFixed(1)} KB)</span></span>
                <button type="button" onClick={() => { setUploadName(''); setUploadYAML(''); setUploadSize(0); }} className="inline-flex items-center gap-1 text-slate-400 hover:text-rose-300">
                  <Trash2 className="h-3.5 w-3.5" /> {c.clearFile}
                </button>
              </div>
              <textarea className="seaport-input h-56 w-full font-mono text-[12px]" value={uploadYAML} onChange={(e) => setUploadYAML(e.target.value)} spellCheck={false} />
            </div>
          )}
        </div>
      )}

      {method === 'git_repository' && (
        <div className="space-y-4">
          <SectionTitle>{c.gitTitle}</SectionTitle>
          <Toggle id="cs-auth" checked={authEnabled} onChange={setAuthEnabled} label={c.authentication} />
          {authEnabled && (
            <div className="grid grid-cols-1 gap-3 rounded-lg border border-slate-800 bg-slate-900/40 p-3 md:grid-cols-2">
              <div>
                <label htmlFor="cs-user" className={labelCls}>{c.username}</label>
                <input id="cs-user" className="seaport-input w-full" autoComplete="off" value={authUser} onChange={(e) => setAuthUser(e.target.value)} placeholder="git" />
              </div>
              <div>
                <label htmlFor="cs-pass" className={labelCls}>{c.password}</label>
                <input id="cs-pass" type="password" className="seaport-input w-full" autoComplete="new-password" value={authPass} onChange={(e) => setAuthPass(e.target.value)} />
                <p className="mt-1 inline-flex items-center gap-1 text-[11px] text-emerald-300"><Lock className="h-3 w-3" /> {c.passwordVault}</p>
              </div>
            </div>
          )}
          <div>
            <label htmlFor="cs-repo" className={labelCls}>{c.repoUrl} *</label>
            <input id="cs-repo" className={`seaport-input w-full font-mono ${touched && repoErr ? 'border-rose-500' : ''}`} placeholder="https://github.com/org/repo.git" value={repoURL} onChange={(e) => setRepoURL(e.target.value)} />
            {touched && repoErr && <p className="mt-1 text-[11px] text-amber-400">{repoErr}</p>}
          </div>
          <Toggle id="cs-skip-tls" checked={skipTLS} onChange={setSkipTLS} label={c.skipTls} />
          <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
            <div>
              <label htmlFor="cs-ref" className={labelCls}>{c.reference}</label>
              <input id="cs-ref" className="seaport-input w-full font-mono" placeholder="refs/heads/main" value={reference} onChange={(e) => setReference(e.target.value)} />
              <p className="mt-1 text-[11px] text-slate-500">{c.referenceHint}</p>
            </div>
            <div>
              <label htmlFor="cs-path" className={labelCls}>{c.composePath}</label>
              <input id="cs-path" className="seaport-input w-full font-mono" placeholder="docker-compose.yml" value={composePath} onChange={(e) => setComposePath(e.target.value)} />
              <p className="mt-1 text-[11px] text-slate-500">{c.composePathHint}</p>
            </div>
          </div>
          <div>
            <span className={labelCls}>{c.additionalPaths}</span>
            <div className="space-y-2">
              {additionalPaths.map((p, i) => (
                <div key={i} className="flex gap-2">
                  <input
                    className="seaport-input w-full font-mono"
                    placeholder="docker-compose.prod.yml"
                    value={p}
                    onChange={(e) => setAdditionalPaths((prev) => prev.map((x, j) => (j === i ? e.target.value : x)))}
                  />
                  <button type="button" onClick={() => setAdditionalPaths((prev) => prev.filter((_, j) => j !== i))} className="rounded-md border border-slate-700 px-2 text-slate-400 hover:text-rose-300" aria-label="Remove path">
                    <Trash2 className="h-4 w-4" />
                  </button>
                </div>
              ))}
              <button type="button" onClick={() => setAdditionalPaths((prev) => [...prev, ''])} className="seaport-btn-secondary text-xs">
                <Plus className="h-3.5 w-3.5" /> {c.addFile}
              </button>
            </div>
          </div>
          <Toggle id="cs-gitops" checked={gitopsUpdates} onChange={setGitopsUpdates} label={c.gitopsUpdates} />
          {gitopsUpdates && (
            <div className="space-y-3 rounded-lg border border-amber-500/30 bg-amber-500/5 p-3 text-xs text-amber-100">
              <p className="flex items-start gap-2"><Info className="mt-0.5 h-4 w-4 shrink-0" /> {c.gitopsHint}</p>
              <div>
                <label htmlFor="cs-whsec" className={labelCls}>{c.webhookSecret}</label>
                <input id="cs-whsec" type="password" autoComplete="new-password" className="seaport-input w-full" value={webhookSecret} onChange={(e) => setWebhookSecret(e.target.value)} />
              </div>
            </div>
          )}
        </div>
      )}

      {method === 'custom_template' && (
        <div className="space-y-3">
          <SectionTitle>{c.methodTemplate}</SectionTitle>
          <div className="inline-flex rounded-lg border border-slate-800 bg-slate-900/60 p-0.5 text-xs" role="tablist" aria-label={c.templateSource}>
            {(['custom', 'builtin'] as const).map((src) => (
              <button
                key={src}
                type="button"
                role="tab"
                aria-selected={tplSource === src}
                onClick={() => setTplSource(src)}
                className={`rounded-md px-3 py-1 ${tplSource === src ? 'bg-cyan-500 text-slate-950' : 'text-slate-300 hover:text-slate-100'}`}
              >
                {src === 'custom' ? c.customBlueprints : c.builtinTemplates}
              </button>
            ))}
          </div>
          {customTpls === null ? (
            <div className="flex items-center gap-2 text-xs text-slate-400"><Loader2 className="h-4 w-4 animate-spin" /> Loading…</div>
          ) : tplList.length === 0 ? (
            <p className="text-xs text-slate-500">{c.noTemplates}</p>
          ) : (
            <div className="grid max-h-56 grid-cols-1 gap-2 overflow-y-auto sm:grid-cols-2 xl:grid-cols-3">
              {tplList.map((tpl) => (
                <button
                  key={tpl.id}
                  type="button"
                  onClick={() => setTplId(tpl.id)}
                  className={`rounded-lg border p-3 text-left text-xs ${tplId === tpl.id ? 'border-cyan-400 bg-cyan-500/10' : 'border-slate-800 bg-slate-900/50 hover:border-slate-600'}`}
                >
                  <span className="block font-semibold text-slate-100">{tpl.name}</span>
                  <span className="line-clamp-2 block text-slate-400">{tpl.description || tpl.category}</span>
                </button>
              ))}
            </div>
          )}
          {selectedTpl && (
            <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
              <div className="space-y-2">
                <span className={labelCls}>{c.templateVariables}</span>
                {(selectedTpl.variables || []).length === 0 && <p className="text-xs text-slate-500">—</p>}
                {(selectedTpl.variables || []).map((v) => (
                  <div key={v.name}>
                    <label className="mb-0.5 block text-[11px] text-slate-300">{v.label || v.name} <span className="font-mono text-slate-500">${'{'}{v.name}{'}'}</span></label>
                    <input
                      className="seaport-input w-full"
                      type={/pass|secret|token/i.test(v.name) ? 'password' : 'text'}
                      value={tplValues[v.name] ?? ''}
                      onChange={(e) => setTplValues((prev) => ({ ...prev, [v.name]: e.target.value }))}
                    />
                  </div>
                ))}
              </div>
              <div>
                <span className={labelCls}>{c.preview}</span>
                <pre className="max-h-72 overflow-auto rounded-lg border border-slate-800 bg-slate-950 p-3 font-mono text-[11px] text-slate-300">{tplPreview}</pre>
              </div>
            </div>
          )}
        </div>
      )}

      {/* Environment variables */}
      <div className="space-y-3">
        <SectionTitle>{c.envTitle}</SectionTitle>
        <div className="rounded-lg border border-cyan-500/40 bg-cyan-500/10 p-3 text-xs text-cyan-50">
          <p className="mb-1 flex items-center gap-2 font-semibold"><Info className="h-4 w-4" /> {c.envInfoTitle}</p>
          <p className={method === 'git_repository' ? 'font-medium' : 'opacity-80'}>{c.envInfoGit}</p>
          <p className={method !== 'git_repository' ? 'font-medium' : 'opacity-80'}>{c.envInfoOther}</p>
        </div>
        <div className="flex flex-wrap items-center gap-2 text-xs">
          <div className="inline-flex rounded-lg border border-slate-800 bg-slate-900/60 p-0.5">
            {(['simple', 'advanced'] as const).map((m) => (
              <button key={m} type="button" onClick={() => switchEnvMode(m)} className={`rounded-md px-3 py-1 ${envMode === m ? 'bg-cyan-500 text-slate-950' : 'text-slate-300'}`}>
                {m === 'simple' ? c.simpleMode : c.advancedMode}
              </button>
            ))}
          </div>
          {envMode === 'simple' && (
            <button type="button" className="seaport-btn-secondary text-xs" onClick={() => setEnvPairs((p) => [...p, { key: '', value: '' }])}>
              <Plus className="h-3.5 w-3.5" /> {c.addEnvVar}
            </button>
          )}
          <button type="button" className="seaport-btn-secondary text-xs" onClick={() => envFileRef.current?.click()}>
            <UploadCloud className="h-3.5 w-3.5" /> {c.loadEnvFile}
          </button>
          <input ref={envFileRef} type="file" accept=".env,text/plain" className="hidden" onChange={(e) => { handleEnvFile(e.target.files?.[0]); e.target.value = ''; }} />
        </div>
        {envMode === 'simple' ? (
          envPairs.length > 0 && (
            <div className="space-y-2">
              {envPairs.map((p, i) => (
                <div key={i} className="grid grid-cols-[1fr_1fr_auto] gap-2">
                  <input className="seaport-input font-mono" placeholder="KEY" value={p.key} onChange={(e) => setEnvPairs((prev) => prev.map((x, j) => (j === i ? { ...x, key: e.target.value } : x)))} />
                  <input className="seaport-input font-mono" placeholder="value" value={p.value} onChange={(e) => setEnvPairs((prev) => prev.map((x, j) => (j === i ? { ...x, value: e.target.value } : x)))} />
                  <button type="button" onClick={() => setEnvPairs((prev) => prev.filter((_, j) => j !== i))} className="rounded-md border border-slate-700 px-2 text-slate-400 hover:text-rose-300" aria-label="Remove variable">
                    <Trash2 className="h-4 w-4" />
                  </button>
                </div>
              ))}
            </div>
          )
        ) : (
          <textarea className="seaport-input h-36 w-full font-mono text-[12px]" placeholder={'KEY=value\nOTHER=value'} value={envText} onChange={(e) => setEnvText(e.target.value)} spellCheck={false} />
        )}
      </div>

      {/* Access control */}
      <div className="space-y-3">
        <SectionTitle>{c.accessControl}</SectionTitle>
        <Toggle id="cs-access" checked={accessEnabled} onChange={setAccessEnabled} label={c.enableAccessControl} />
        {accessEnabled && (
          <div className="grid grid-cols-1 gap-3 md:grid-cols-2">
            {([
              { id: 'administrators' as const, label: c.administrators, desc: c.administratorsDesc, icon: <ShieldCheck className="h-5 w-5" /> },
              { id: 'restricted' as const, label: c.restricted, desc: c.restrictedDesc, icon: <Users className="h-5 w-5" /> },
            ]).map((opt) => (
              <button
                key={opt.id}
                type="button"
                onClick={() => setAccessMode(opt.id)}
                aria-pressed={accessMode === opt.id}
                className={`flex items-center gap-3 rounded-xl border p-4 text-left ${accessMode === opt.id ? 'border-cyan-400 bg-cyan-500/10' : 'border-slate-800 bg-slate-900/50 hover:border-slate-600'}`}
              >
                <span className="text-cyan-300">{opt.icon}</span>
                <span>
                  <span className="block text-sm font-semibold text-slate-100">{opt.label}</span>
                  <span className="block text-[11px] text-slate-400">{opt.desc}</span>
                </span>
              </button>
            ))}
          </div>
        )}
      </div>

      {/* Actions */}
      <div className="flex flex-wrap items-center gap-3 border-t border-slate-800 pt-4">
        <button type="submit" disabled={submitting} className="seaport-btn-primary">
          {submitting ? <Loader2 className="h-4 w-4 animate-spin" /> : method === 'git_repository' ? <KeyRound className="h-4 w-4" /> : <Check className="h-4 w-4" />}
          {submitting ? c.deploying : deployNow ? c.deployStack : c.saveStack}
        </button>
        <button type="button" onClick={onCancel} className="seaport-btn-secondary">{c.cancel}</button>
      </div>
    </form>
  );
}
