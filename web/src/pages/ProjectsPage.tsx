import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { KeyRound, Plus, Trash2 } from 'lucide-react';
import { apiFetch, type StackItem } from '../api/client';
import { useI18n } from '../i18n';

interface Props {
  orgId: string;
  projectId: string;
  envId: string;
}

export function ProjectsPage({ orgId, projectId, envId }: Props) {
  const { t } = useI18n();
  const [secKey, setSecKey] = useState('');
  const [secVal, setSecVal] = useState('');
  const [secScope, setSecScope] = useState<'org' | 'project' | 'env'>('env');

  const [gitStackId, setGitStackId] = useState('');
  const [gitRepo, setGitRepo] = useState('');
  const [gitBranch, setGitBranch] = useState('main');
  const [gitWatch, setGitWatch] = useState('apps/web/**');
  const [gitSecret, setGitSecret] = useState('');

  const [pxStackId, setPxStackId] = useState('');
  const [pxDomains, setPxDomains] = useState('app.example.com');
  const [pxUpstream, setPxUpstream] = useState('172.18.0.5:8080');
  const [pxChallenge, setPxChallenge] = useState<'http-01' | 'dns-01'>('http-01');
  const [pxDNS, setPxDNS] = useState('cloudflare');

  const secretsQ = useQuery({
    queryKey: ['secrets', orgId],
    queryFn: () => apiFetch<Array<{ id: string; scope_type: string; key_name: string; key_version: number }>>(`/api/v1/secrets?org_id=${orgId}`),
    enabled: !!orgId,
  });
  const stacksQ = useQuery({ queryKey: ['stacks'], queryFn: () => apiFetch<StackItem[]>('/api/v1/stacks') });
  const routesQ = useQuery({ queryKey: ['proxy_routes'], queryFn: () => apiFetch<Array<{ id: string; driver: string; domains: string[]; upstream_addrs: string[]; challenge_type: string }>>('/api/v1/proxy/routes') });
  const jobsQ = useQuery({ queryKey: ['jobs'], queryFn: () => apiFetch<Array<{ id: string; job_type: string; state: string; server_partition: string; service_fifo_key: string; attempt: number }>>('/api/v1/jobs') });

  async function saveSecret(e: React.FormEvent) {
    e.preventDefault();
    const scopeId = secScope === 'org' ? orgId : secScope === 'project' ? projectId : envId;
    await apiFetch('/api/v1/secrets', {
      method: 'POST',
      body: JSON.stringify({ org_id: orgId, scope_type: secScope, scope_id: scopeId, key_name: secKey, value: secVal }),
    });
    setSecKey('');
    setSecVal('');
    void secretsQ.refetch();
  }

  async function saveGitOps(e: React.FormEvent) {
    e.preventDefault();
    const sid = gitStackId || stacksQ.data?.[0]?.id;
    if (!sid) return;
    await apiFetch('/api/v1/gitops/sources', {
      method: 'POST',
      body: JSON.stringify({
        stack_id: sid,
        provider: 'github',
        repo_url: gitRepo,
        branch: gitBranch,
        watch_paths: gitWatch.split(',').map((s) => s.trim()).filter(Boolean),
        webhook_secret: gitSecret,
        pr_preview_enabled: true,
      }),
    });
    setGitRepo('');
  }

  async function saveProxyRoute(e: React.FormEvent) {
    e.preventDefault();
    const sid = pxStackId || stacksQ.data?.[0]?.id;
    if (!sid) return;
    await apiFetch('/api/v1/proxy/routes', {
      method: 'POST',
      body: JSON.stringify({
        stack_id: sid,
        domains: pxDomains.split(',').map((s) => s.trim()).filter(Boolean),
        upstream_addrs: pxUpstream.split(',').map((s) => s.trim()).filter(Boolean),
        enable_tls: true,
        challenge_type: pxChallenge,
        dns_provider: pxChallenge === 'dns-01' ? pxDNS : '',
      }),
    });
    void routesQ.refetch();
  }

  return (
    <div className="space-y-6">
      <h2 className="text-xl font-bold">{t.projects.title}</h2>

      <div className="grid grid-cols-1 gap-6 lg:grid-cols-2">
        <div className="seaport-card space-y-4 p-5">
          <div className="flex items-center gap-2 font-semibold"><KeyRound className="h-4 w-4 text-cyan-400" /> {t.projects.vault}</div>
          <form onSubmit={saveSecret} className="grid grid-cols-1 gap-2 sm:grid-cols-4">
            <select className="seaport-input" value={secScope} onChange={(e) => setSecScope(e.target.value as 'org' | 'project' | 'env')}>
              <option value="org">org</option>
              <option value="project">project</option>
              <option value="env">env</option>
            </select>
            <input className="seaport-input" placeholder="KEY_NAME" required value={secKey} onChange={(e) => setSecKey(e.target.value)} />
            <input className="seaport-input" type="password" placeholder="Secret Value" required value={secVal} onChange={(e) => setSecVal(e.target.value)} />
            <button type="submit" className="seaport-btn-primary"><Plus className="h-4 w-4" /> Encrypt</button>
          </form>
          <div className="space-y-1.5 text-xs">
            {(secretsQ.data || []).map((s) => (
              <div key={s.id} className="flex items-center justify-between rounded border border-slate-800 bg-slate-950/70 px-3 py-2">
                <span className="font-mono font-semibold text-cyan-300">{s.key_name}</span>
                <span className="rounded bg-slate-800 px-2 py-0.5 text-slate-400">scope: {s.scope_type} (v{s.key_version})</span>
                <button
                  type="button"
                  onClick={async () => {
                    await apiFetch(`/api/v1/secrets/${s.id}?org_id=${orgId}`, { method: 'DELETE' });
                    void secretsQ.refetch();
                  }}
                  className="text-rose-400 hover:text-rose-300"
                >
                  <Trash2 className="h-3.5 w-3.5" />
                </button>
              </div>
            ))}
          </div>
        </div>

        <div className="seaport-card space-y-4 p-5">
          <div className="font-semibold">{t.projects.proxy}</div>
          <form onSubmit={saveProxyRoute} className="space-y-2 text-xs">
            <select className="seaport-input" value={pxStackId} onChange={(e) => setPxStackId(e.target.value)}>
              {(stacksQ.data || []).map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
            </select>
            <div className="grid grid-cols-2 gap-2">
              <input className="seaport-input" placeholder="Domains (comma-separated)" value={pxDomains} onChange={(e) => setPxDomains(e.target.value)} />
              <input className="seaport-input" placeholder="Upstream (172.18.0.5:8080)" value={pxUpstream} onChange={(e) => setPxUpstream(e.target.value)} />
            </div>
            <div className="grid grid-cols-2 gap-2">
              <select className="seaport-input" value={pxChallenge} onChange={(e) => setPxChallenge(e.target.value as 'http-01' | 'dns-01')}>
                <option value="http-01">ACME HTTP-01</option>
                <option value="dns-01">Wildcard ACME DNS-01</option>
              </select>
              {pxChallenge === 'dns-01' && (
                <select className="seaport-input" value={pxDNS} onChange={(e) => setPxDNS(e.target.value)}>
                  <option value="cloudflare">Cloudflare</option>
                  <option value="route53">AWS Route53</option>
                  <option value="ovh">OVH</option>
                </select>
              )}
            </div>
            <button type="submit" className="seaport-btn-primary">Apply Route</button>
          </form>
          <div className="space-y-1.5 text-xs">
            {(routesQ.data || []).map((r) => (
              <div key={r.id} className="flex justify-between rounded border border-slate-800 bg-slate-950/70 px-3 py-2 font-mono">
                <span className="text-emerald-300">{(r.domains || []).join(', ')}</span>
                <span className="text-slate-400">{(r.upstream_addrs || []).join(', ')} [{r.driver}/{r.challenge_type}]</span>
              </div>
            ))}
          </div>
        </div>
      </div>

      <div className="grid grid-cols-1 gap-6 lg:grid-cols-2">
        <div className="seaport-card space-y-3 p-5">
          <div className="font-semibold">{t.projects.gitops}</div>
          <form onSubmit={saveGitOps} className="space-y-2 text-xs">
            <select className="seaport-input" value={gitStackId} onChange={(e) => setGitStackId(e.target.value)}>
              {(stacksQ.data || []).map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
            </select>
            <input className="seaport-input" placeholder="https://github.com/org/repo" required value={gitRepo} onChange={(e) => setGitRepo(e.target.value)} />
            <div className="grid grid-cols-3 gap-2">
              <input className="seaport-input" placeholder="branch" value={gitBranch} onChange={(e) => setGitBranch(e.target.value)} />
              <input className="seaport-input" placeholder="watch paths" value={gitWatch} onChange={(e) => setGitWatch(e.target.value)} />
              <input className="seaport-input" placeholder="HMAC Secret" value={gitSecret} onChange={(e) => setGitSecret(e.target.value)} />
            </div>
            <button type="submit" className="seaport-btn-secondary">Save GitOps Webhook</button>
          </form>
        </div>

        <div className="seaport-card space-y-3 p-5">
          <div className="font-semibold">{t.projects.jobs}</div>
          <div className="max-h-60 space-y-1.5 overflow-auto text-xs">
            {(jobsQ.data || []).map((j) => (
              <div key={j.id} className="flex items-center justify-between rounded border border-slate-800 bg-slate-950/70 px-3 py-2 font-mono">
                <span>{j.job_type}</span>
                <span className="text-slate-500">fifo={j.service_fifo_key}</span>
                <span className="rounded bg-slate-800 px-2 py-0.5 text-cyan-300">{j.state} (try {j.attempt})</span>
              </div>
            ))}
          </div>
        </div>
      </div>
    </div>
  );
}
