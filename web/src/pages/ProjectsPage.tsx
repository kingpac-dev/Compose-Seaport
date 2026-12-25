import { useEffect, useMemo, useState } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { Building2, Check, Copy, GitBranch, KeyRound, Plus, RefreshCw, Search, ShieldCheck, Trash2, X, XCircle } from 'lucide-react';
import { apiFetch, type Environment, type GitSourceItem, type Project, type ProxyRouteItem, type StackItem } from '../api/client';
import { copyToClipboard } from '../api/clipboard';
import { useConfirm } from '../components/ConfirmDialog';
import { TableRowsSkeleton } from '../components/Skeleton';
import { useToast } from '../components/ToastProvider';
import { useI18n } from '../i18n';

interface Props {
  orgId: string;
  projectId: string;
  envId: string;
}

function toSlug(v: string): string {
  return v.toLowerCase().trim().replace(/[^a-z0-9_-]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 63);
}

export function ProjectsPage({ orgId, projectId, envId }: Props) {
  const { t } = useI18n();
  const toast = useToast();
  const confirm = useConfirm();
  const qc = useQueryClient();

  const [section, setSection] = useState<'tenants' | 'vault' | 'proxy' | 'gitops'>('tenants');
  const [searchQuery, setSearchQuery] = useState('');
  const [jobStateFilter, setJobStateFilter] = useState<'all' | 'queued' | 'running' | 'failed' | 'completed'>('all');
  const [autoRefreshJobs, setAutoRefreshJobs] = useState(false);

  // Org / Project / Env creation
  const [orgName, setOrgName] = useState('');
  const [projName, setProjName] = useState('');
  const [envName, setEnvName] = useState('');

  const [secKey, setSecKey] = useState('');
  const [secVal, setSecVal] = useState('');
  const [secScope, setSecScope] = useState<'org' | 'project' | 'env'>('env');

  const [gitStackId, setGitStackId] = useState('');
  const [gitProvider, setGitProvider] = useState<'github' | 'gitlab'>('github');
  const [gitRepo, setGitRepo] = useState('');
  const [gitBranch, setGitBranch] = useState('main');
  const [gitWatch, setGitWatch] = useState('apps/web/**');
  const [gitSecret, setGitSecret] = useState('');
  const [gitPreview, setGitPreview] = useState(false);
  const [gitPreviewEnv, setGitPreviewEnv] = useState('');
  const [copiedWebhookId, setCopiedWebhookId] = useState('');

  const [pxStackId, setPxStackId] = useState('');
  const [pxDomains, setPxDomains] = useState('app.example.com');
  const [pxUpstream, setPxUpstream] = useState('172.18.0.5:8080');
  const [pxChallenge, setPxChallenge] = useState<'http-01' | 'dns-01'>('http-01');
  const [pxDNS, setPxDNS] = useState('cloudflare');
  const [pxGeoRegion, setPxGeoRegion] = useState('global');
  const [pxLBPolicy, setPxLBPolicy] = useState<'first' | 'round_robin' | 'least_conn'>('first');
  const [pxHealthPath, setPxHealthPath] = useState('/healthz');
  const [pxFailoverAddrs, setPxFailoverAddrs] = useState('');

  const [maxStacksInput, setMaxStacksInput] = useState('');
  const [savingQuota, setSavingQuota] = useState(false);

  const orgQS = orgId ? `?org_id=${encodeURIComponent(orgId)}` : '';

  const quotasQ = useQuery({
    queryKey: ['org_quotas', orgId],
    queryFn: () =>
      apiFetch<{
        org_id: string;
        org_name: string;
        org_slug: string;
        max_stacks: number;
        current_stacks: number;
        utilization_pct: number;
        projects: number;
        environments: number;
        nodes: number;
        endpoints: number;
        secrets: number;
      }>(`/api/v1/orgs/${encodeURIComponent(orgId)}/quotas`),
    enabled: !!orgId,
  });

  useEffect(() => {
    setMaxStacksInput(quotasQ.data?.max_stacks != null ? String(quotasQ.data.max_stacks) : '');
  }, [orgId, quotasQ.data?.max_stacks]);

  const projectsQ = useQuery({
    queryKey: ['projects', orgId, 'manage'],
    queryFn: () => apiFetch<Project[]>(`/api/v1/projects?org_id=${encodeURIComponent(orgId)}`),
    enabled: !!orgId,
  });
  const envsQ = useQuery({
    queryKey: ['envs', projectId, 'manage'],
    queryFn: () => apiFetch<Environment[]>(`/api/v1/environments?project_id=${encodeURIComponent(projectId)}`),
    enabled: !!projectId,
  });

  const secretsQ = useQuery({
    queryKey: ['secrets', orgId],
    queryFn: () => apiFetch<Array<{ id: string; scope_type: string; key_name: string; key_version: number }>>(`/api/v1/secrets?org_id=${encodeURIComponent(orgId)}`),
    enabled: !!orgId,
  });
  const stacksQ = useQuery({ queryKey: ['stacks', orgId], queryFn: () => apiFetch<StackItem[]>(`/api/v1/stacks${orgQS}`) });
  const routesQ = useQuery({
    queryKey: ['proxy_routes', orgId],
    queryFn: () => apiFetch<ProxyRouteItem[]>(`/api/v1/proxy/routes${orgQS}`),
  });
  const gitSourcesQ = useQuery({
    queryKey: ['gitops_sources', orgId],
    queryFn: () => apiFetch<GitSourceItem[]>(`/api/v1/gitops/sources${orgQS}`),
  });
  const jobsQ = useQuery({
    queryKey: ['jobs', orgId],
    queryFn: () => apiFetch<Array<{ id: string; job_type: string; state: string; server_partition: string; service_fifo_key: string; attempt: number; last_error?: string }>>(`/api/v1/jobs${orgQS}`),
    refetchInterval: autoRefreshJobs ? 5000 : false,
  });

  async function createOrg(e: React.FormEvent) {
    e.preventDefault();
    try {
      await apiFetch('/api/v1/orgs', {
        method: 'POST',
        body: JSON.stringify({ name: orgName.trim(), slug: toSlug(orgName) }),
      });
      setOrgName('');
      toast.success('Organization created.');
      await qc.invalidateQueries({ queryKey: ['orgs'] });
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to create organization');
    }
  }

  async function createProject(e: React.FormEvent) {
    e.preventDefault();
    try {
      await apiFetch('/api/v1/projects', {
        method: 'POST',
        body: JSON.stringify({ org_id: orgId, name: projName.trim(), slug: toSlug(projName) }),
      });
      setProjName('');
      toast.success('Project created (with default production environment).');
      await qc.invalidateQueries({ queryKey: ['projects'] });
      await qc.invalidateQueries({ queryKey: ['envs'] });
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to create project');
    }
  }

  async function createEnvironment(e: React.FormEvent) {
    e.preventDefault();
    try {
      await apiFetch('/api/v1/environments', {
        method: 'POST',
        body: JSON.stringify({ project_id: projectId, name: envName.trim(), slug: toSlug(envName) }),
      });
      setEnvName('');
      toast.success('Environment created.');
      await qc.invalidateQueries({ queryKey: ['envs'] });
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to create environment');
    }
  }

  async function deleteProject(id: string, name: string) {
    const ok = await confirm({
      title: `Delete project "${name}"?`,
      description: 'Deletes the project and its empty environments (blocked if active stacks exist).',
      confirmLabel: 'Delete Project',
      tone: 'danger',
    });
    if (!ok) return;
    try {
      await apiFetch(`/api/v1/projects/${encodeURIComponent(id)}`, { method: 'DELETE' });
      toast.success(`Deleted project "${name}".`);
      await qc.invalidateQueries({ queryKey: ['projects'] });
      await qc.invalidateQueries({ queryKey: ['projects_list'] });
      await qc.invalidateQueries({ queryKey: ['envs'] });
      await qc.invalidateQueries({ queryKey: ['org_quotas'] });
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to delete project');
    }
  }

  async function deleteEnvironment(id: string, name: string) {
    const ok = await confirm({
      title: `Delete environment "${name}"?`,
      description: 'Deletes this environment (blocked if active stacks still belong to it).',
      confirmLabel: 'Delete Environment',
      tone: 'danger',
    });
    if (!ok) return;
    try {
      await apiFetch(`/api/v1/environments/${encodeURIComponent(id)}`, { method: 'DELETE' });
      toast.success(`Deleted environment "${name}".`);
      await qc.invalidateQueries({ queryKey: ['envs'] });
      await qc.invalidateQueries({ queryKey: ['envs_list'] });
      await qc.invalidateQueries({ queryKey: ['org_quotas'] });
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to delete environment');
    }
  }

  async function saveSecret(e: React.FormEvent) {
    e.preventDefault();
    const scopeId = secScope === 'org' ? orgId : secScope === 'project' ? projectId : envId;
    try {
      await apiFetch('/api/v1/secrets', {
        method: 'POST',
        body: JSON.stringify({ org_id: orgId, scope_type: secScope, scope_id: scopeId, key_name: secKey, value: secVal }),
      });
      setSecKey('');
      setSecVal('');
      toast.success('Secret encrypted and stored in Envelope Vault.');
      void secretsQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to save secret');
    }
  }

  async function rotateOrgDEK() {
    if (!orgId) return;
    const ok = await confirm({
      title: 'Rotate Organization Tenant DEK?',
      description: 'All sealed secrets in this organization will be re-encrypted with fresh AES-256-GCM nonces.',
      confirmLabel: 'Rotate DEK',
      tone: 'warning',
    });
    if (!ok) return;
    try {
      const res = await apiFetch<{ key_version: number; rotated_secrets: number }>(
        `/api/v1/secrets/rotate-dek?org_id=${encodeURIComponent(orgId)}`,
        { method: 'POST' }
      );
      toast.success(`Vault DEK rotated to v${res.key_version} (${res.rotated_secrets} secret(s) re-encrypted).`);
      void secretsQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to rotate org DEK');
    }
  }

  async function deleteSecret(id: string, keyName: string) {
    const ok = await confirm({
      title: `Delete secret "${keyName}" from Vault?`,
      description: 'Stacks referencing this Vault secret on next compose resolution will lose access to it.',
      confirmLabel: 'Delete Secret',
      tone: 'danger',
    });
    if (!ok) return;
    try {
      await apiFetch(`/api/v1/secrets/${encodeURIComponent(id)}?org_id=${encodeURIComponent(orgId)}`, { method: 'DELETE' });
      toast.success(`Deleted secret "${keyName}".`);
      void secretsQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to delete secret');
    }
  }

  async function saveGitOps(e: React.FormEvent) {
    e.preventDefault();
    const sid = gitStackId || stacksQ.data?.[0]?.id;
    if (!sid) {
      toast.error('Select a stack first.');
      return;
    }
    try {
      await apiFetch('/api/v1/gitops/sources', {
        method: 'POST',
        body: JSON.stringify({
          stack_id: sid,
          provider: gitProvider,
          repo_url: gitRepo,
          branch: gitBranch,
          watch_paths: gitWatch.split(',').map((s) => s.trim()).filter(Boolean),
          webhook_secret: gitSecret,
          pr_preview_enabled: gitPreview,
          preview_env: gitPreview ? gitPreviewEnv : '',
        }),
      });
      setGitRepo('');
      setGitSecret('');
      setGitPreview(false);
      setGitPreviewEnv('');
      toast.success('GitOps webhook source saved.');
      void gitSourcesQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to save GitOps source');
    }
  }

  // Loads a saved source into the form. Secrets are never sent back, so blank fields keep the stored values.
  function editGitSource(g: GitSourceItem) {
    setGitStackId(g.stack_id);
    setGitProvider(g.provider === 'gitlab' ? 'gitlab' : 'github');
    setGitRepo(g.repo_url);
    setGitBranch(g.branch);
    setGitWatch((g.watch_paths || []).join(', '));
    setGitSecret('');
    setGitPreview(g.pr_preview_enabled);
    setGitPreviewEnv('');
  }

  async function copyWebhookURL(id: string, stackId: string) {
    const url = `${window.location.origin}/api/v1/webhooks/git/${encodeURIComponent(stackId)}`;
    const ok = await copyToClipboard(url);
    if (ok) {
      setCopiedWebhookId(id);
      setTimeout(() => setCopiedWebhookId(''), 2000);
    } else {
      toast.error('Clipboard copy failed — copy the webhook URL manually.');
    }
  }

  async function syncGitSource(id: string, repoURL: string) {
    try {
      const job = await apiFetch<{ id: string }>(`/api/v1/gitops/sources/${encodeURIComponent(id)}/sync`, { method: 'POST' });
      toast.success(`Enqueued GitOps sync for "${repoURL}" (job ${job.id}).`);
      void jobsQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to trigger GitOps sync');
    }
  }

  async function deleteGitSource(id: string, repoURL: string) {
    const ok = await confirm({
      title: `Delete GitOps webhook source "${repoURL}"?`,
      description: 'Future Git push webhooks for this source will stop triggering rollouts.',
      confirmLabel: 'Delete Source',
      tone: 'danger',
    });
    if (!ok) return;
    try {
      await apiFetch(`/api/v1/gitops/sources/${encodeURIComponent(id)}`, { method: 'DELETE' });
      toast.success('GitOps webhook source deleted.');
      void gitSourcesQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to delete GitOps source');
    }
  }

  async function saveProxyRoute(e: React.FormEvent) {
    e.preventDefault();
    const sid = pxStackId || stacksQ.data?.[0]?.id;
    if (!sid) {
      toast.error('Select a stack first.');
      return;
    }
    try {
      await apiFetch('/api/v1/proxy/routes', {
        method: 'POST',
        body: JSON.stringify({
          stack_id: sid,
          domains: pxDomains.split(',').map((s) => s.trim()).filter(Boolean),
          upstream_addrs: pxUpstream.split(',').map((s) => s.trim()).filter(Boolean),
          enable_tls: true,
          challenge_type: pxChallenge,
          dns_provider: pxChallenge === 'dns-01' ? pxDNS : '',
          geo_region: pxGeoRegion.trim() || 'global',
          lb_policy: pxLBPolicy,
          health_path: pxHealthPath.trim(),
          failover_addrs: pxFailoverAddrs.split(',').map((s) => s.trim()).filter(Boolean),
        }),
      });
      toast.success('Proxy route applied.');
      void routesQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to apply proxy route');
    }
  }

  async function deleteProxyRoute(id: string, domains: string[]) {
    const ok = await confirm({
      title: `Delete proxy route for "${domains.join(', ')}"?`,
      description: 'Incoming HTTPS ingress traffic for these domain(s) will stop routing to this stack.',
      confirmLabel: 'Delete Route',
      tone: 'danger',
    });
    if (!ok) return;
    try {
      await apiFetch(`/api/v1/proxy/routes/${encodeURIComponent(id)}`, { method: 'DELETE' });
      toast.success('Proxy route deleted.');
      void routesQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to delete proxy route');
    }
  }

  async function retryJob(id: string) {
    try {
      await apiFetch(`/api/v1/jobs/${encodeURIComponent(id)}/retry`, { method: 'POST' });
      toast.success(`Job "${id.slice(0, 8)}" re-enqueued.`);
      void jobsQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to retry job');
    }
  }

  async function cancelJob(id: string) {
    const ok = await confirm({
      title: `Cancel job "${id.slice(0, 12)}"?`,
      description: 'Aborts the queued or active control-plane job.',
      confirmLabel: 'Cancel Job',
      tone: 'danger',
    });
    if (!ok) return;
    try {
      await apiFetch(`/api/v1/jobs/${encodeURIComponent(id)}/cancel`, { method: 'POST' });
      toast.success(`Cancelled job "${id.slice(0, 8)}".`);
      void jobsQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to cancel job');
    }
  }

  async function updateOrgQuota(e: React.FormEvent) {
    e.preventDefault();
    if (!orgId) return;
    const val = Number.parseInt(maxStacksInput || String(quotasQ.data?.max_stacks ?? 100), 10);
    if (!Number.isFinite(val) || val < 1 || val > 10000) {
      toast.error('Max stacks must be between 1 and 10000.');
      return;
    }
    setSavingQuota(true);
    try {
      await apiFetch(`/api/v1/orgs/${encodeURIComponent(orgId)}/quotas`, {
        method: 'PUT',
        body: JSON.stringify({ max_stacks: val }),
      });
      toast.success(`Updated organization stack quota limit to ${val}.`);
      await quotasQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to update quota');
    } finally {
      setSavingQuota(false);
    }
  }

  const normalizedQ = searchQuery.trim().toLowerCase();

  const visibleSecrets = useMemo(() => {
    const raw = secretsQ.data || [];
    if (!normalizedQ) return raw;
    return raw.filter((s) => `${s.key_name} ${s.scope_type}`.toLowerCase().includes(normalizedQ));
  }, [secretsQ.data, normalizedQ]);

  const visibleRoutes = useMemo(() => {
    const raw = routesQ.data || [];
    if (!normalizedQ) return raw;
    return raw.filter((r) => `${(r.domains || []).join(' ')} ${(r.upstream_addrs || []).join(' ')} ${r.geo_region || ''}`.toLowerCase().includes(normalizedQ));
  }, [routesQ.data, normalizedQ]);

  const visibleGitSources = useMemo(() => {
    const raw = gitSourcesQ.data || [];
    if (!normalizedQ) return raw;
    return raw.filter((g) => `${g.repo_url} ${g.branch} ${g.provider}`.toLowerCase().includes(normalizedQ));
  }, [gitSourcesQ.data, normalizedQ]);

  const visibleJobs = useMemo(() => {
    const raw = jobsQ.data || [];
    return raw.filter((j) => {
      const st = (j.state || '').toLowerCase();
      if (jobStateFilter === 'completed' && st !== 'completed' && st !== 'succeeded' && st !== 'done') return false;
      if (jobStateFilter === 'failed' && st !== 'failed' && st !== 'error') return false;
      if (jobStateFilter === 'queued' && st !== 'queued') return false;
      if (jobStateFilter === 'running' && st !== 'running') return false;
      if (!normalizedQ) return true;
      return `${j.job_type} ${j.service_fifo_key} ${j.state} ${j.id}`.toLowerCase().includes(normalizedQ);
    });
  }, [jobsQ.data, jobStateFilter, normalizedQ]);

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h2 className="text-xl font-bold">{t.projects.title}</h2>
        <div className="relative">
          <Search className="pointer-events-none absolute left-2.5 top-2 h-3.5 w-3.5 text-slate-400" />
          <input
            data-seaport-search
            type="text"
            value={searchQuery}
            onChange={(e) => setSearchQuery(e.target.value)}
            placeholder="Filter secrets, routes, jobs..."
            className="seaport-input w-56 py-1 pl-8 pr-7 text-xs"
          />
          {searchQuery && (
            <button
              type="button"
              onClick={() => setSearchQuery('')}
              className="absolute right-2 top-1.5 text-slate-400 hover:text-slate-200"
              aria-label="Clear search"
            >
              <X className="h-3.5 w-3.5" />
            </button>
          )}
        </div>
      </div>

      <div className="flex flex-wrap gap-2 border-b border-slate-800 pb-3 text-xs">
        {([
          { id: 'tenants', label: 'Tenants & Quotas', count: (projectsQ.data || []).length },
          { id: 'vault', label: 'Envelope Vault', count: (secretsQ.data || []).length },
          { id: 'proxy', label: 'Reverse Proxy', count: (routesQ.data || []).length },
          { id: 'gitops', label: 'GitOps & Job Queue', count: (jobsQ.data || []).length },
        ] as const).map((tb) => (
          <button
            key={tb.id}
            type="button"
            onClick={() => setSection(tb.id)}
            className={`inline-flex items-center gap-2 rounded-lg px-3.5 py-2 font-semibold transition ${
              section === tb.id ? 'bg-cyan-500 text-slate-950' : 'bg-slate-800/80 text-slate-300 hover:bg-slate-800'
            }`}
          >
            <span>{tb.label}</span>
            <span className={`rounded-full px-1.5 py-0.5 text-[10px] tabular-nums ${section === tb.id ? 'bg-slate-950/20 text-slate-950' : 'bg-slate-900 text-slate-300'}`}>
              {tb.count}
            </span>
          </button>
        ))}
      </div>

      {section === 'tenants' && (
      <div className="space-y-6">

      <div className="seaport-card space-y-3 p-5">
        <div className="flex items-center gap-2 font-semibold"><Building2 className="h-4 w-4 text-sky-400" /> Organizations, Projects & Environments</div>
        <div className="grid grid-cols-1 gap-3 text-xs md:grid-cols-3">
          <form onSubmit={createOrg} className="flex gap-2">
            <input className="seaport-input" placeholder="New Organization Name" required value={orgName} onChange={(e) => setOrgName(e.target.value)} />
            <button type="submit" className="seaport-btn-secondary shrink-0"><Plus className="h-3.5 w-3.5" /> Org</button>
          </form>
          <form onSubmit={createProject} className="flex gap-2">
            <input className="seaport-input" placeholder="New Project Name" required value={projName} onChange={(e) => setProjName(e.target.value)} />
            <button type="submit" disabled={!orgId} className="seaport-btn-secondary shrink-0 disabled:opacity-50"><Plus className="h-3.5 w-3.5" /> Project</button>
          </form>
          <form onSubmit={createEnvironment} className="flex gap-2">
            <input className="seaport-input" placeholder="New Environment (e.g. staging)" required value={envName} onChange={(e) => setEnvName(e.target.value)} />
            <button type="submit" disabled={!projectId} className="seaport-btn-secondary shrink-0 disabled:opacity-50"><Plus className="h-3.5 w-3.5" /> Env</button>
          </form>
        </div>
        {((projectsQ.data || []).length > 0 || (envsQ.data || []).length > 0) && (
          <div className="grid grid-cols-1 gap-3 border-t border-slate-800/80 pt-3 text-[11px] md:grid-cols-2">
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-slate-400">Projects:</span>
              {(projectsQ.data || []).map((p) => (
                <span key={p.id} className="inline-flex items-center gap-1 rounded border border-slate-800 bg-slate-950/70 px-2 py-0.5 text-slate-300">
                  {p.name}
                  <button type="button" onClick={() => void deleteProject(p.id, p.name)} className="text-slate-500 hover:text-rose-400" title={`Delete project ${p.name}`}>
                    <XCircle className="h-3 w-3" />
                  </button>
                </span>
              ))}
            </div>
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-slate-400">Environments:</span>
              {(envsQ.data || []).map((en) => (
                <span key={en.id} className="inline-flex items-center gap-1 rounded border border-slate-800 bg-slate-950/70 px-2 py-0.5 text-slate-300">
                  {en.name}
                  <button type="button" onClick={() => void deleteEnvironment(en.id, en.name)} className="text-slate-500 hover:text-rose-400" title={`Delete environment ${en.name}`}>
                    <XCircle className="h-3 w-3" />
                  </button>
                </span>
              ))}
            </div>
          </div>
        )}
      </div>

      {orgId && quotasQ.data && (
        <div className="seaport-card space-y-3 p-5 text-xs">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="font-semibold text-sm">Organization Resource Quotas ({quotasQ.data.org_name})</div>
            <div className="flex flex-wrap gap-2 font-mono text-[11px] text-slate-300">
              <span className="rounded border border-slate-800 bg-slate-950/70 px-2 py-0.5">projects: {quotasQ.data.projects}</span>
              <span className="rounded border border-slate-800 bg-slate-950/70 px-2 py-0.5">envs: {quotasQ.data.environments}</span>
              <span className="rounded border border-slate-800 bg-slate-950/70 px-2 py-0.5">nodes: {quotasQ.data.nodes}</span>
              <span className="rounded border border-slate-800 bg-slate-950/70 px-2 py-0.5">endpoints: {quotasQ.data.endpoints}</span>
              <span className="rounded border border-slate-800 bg-slate-950/70 px-2 py-0.5">secrets: {quotasQ.data.secrets}</span>
            </div>
          </div>
          <div className="flex flex-wrap items-center justify-between gap-4">
            <div className="min-w-[240px] flex-1 space-y-1.5">
              <div className="flex justify-between text-[11px]">
                <span className="text-slate-400">Managed Stacks Allocation</span>
                <span className="font-mono font-semibold text-slate-200">
                  {quotasQ.data.current_stacks} / {quotasQ.data.max_stacks} ({quotasQ.data.utilization_pct}%)
                </span>
              </div>
              <div className="h-2 w-full overflow-hidden rounded-full bg-slate-800">
                <div
                  className={`h-full transition-all ${
                    quotasQ.data.utilization_pct >= 90
                      ? 'bg-rose-500'
                      : quotasQ.data.utilization_pct >= 70
                        ? 'bg-amber-400'
                        : 'bg-emerald-400'
                  }`}
                  style={{ width: `${Math.min(100, Math.max(0, quotasQ.data.utilization_pct))}%` }}
                />
              </div>
            </div>
            <form onSubmit={updateOrgQuota} className="flex items-center gap-2">
              <label className="text-[11px] text-slate-400">Max Stacks</label>
              <input
                type="number"
                min={1}
                max={10000}
                className="seaport-input w-24 py-1"
                placeholder={String(quotasQ.data.max_stacks)}
                value={maxStacksInput}
                onChange={(e) => setMaxStacksInput(e.target.value)}
              />
              <button type="submit" disabled={savingQuota} className="seaport-btn-secondary py-1">
                {savingQuota ? 'Saving...' : 'Update Quota'}
              </button>
            </form>
          </div>
        </div>
      )}
      </div>
      )}

      {section === 'vault' && (
        <div className="seaport-card space-y-4 p-5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2 font-semibold"><KeyRound className="h-4 w-4 text-cyan-400" /> {t.projects.vault}</div>
            <button
              type="button"
              disabled={!orgId}
              onClick={() => void rotateOrgDEK()}
              className="seaport-btn-secondary py-1 text-[11px] text-amber-300 disabled:opacity-50"
              title="Rotate Organization Tenant DEK & re-encrypt all secrets"
            >
              <RefreshCw className="h-3 w-3" /> Rotate DEK
            </button>
          </div>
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
          {secretsQ.isLoading ? (
            <TableRowsSkeleton rows={3} cols={3} />
          ) : (
            <div className="space-y-1.5 text-xs">
              {visibleSecrets.map((s) => (
                <div key={s.id} className="flex items-center justify-between rounded border border-slate-800 bg-slate-950/70 px-3 py-2">
                  <span className="font-mono font-semibold text-cyan-300">{s.key_name}</span>
                  <span className="rounded bg-slate-800 px-2 py-0.5 tabular-nums text-slate-300">scope: {s.scope_type} (v{s.key_version})</span>
                  <button
                    type="button"
                    onClick={() => void deleteSecret(s.id, s.key_name)}
                    className="text-rose-400 hover:text-rose-300"
                    title="Delete secret"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </div>
              ))}
              {visibleSecrets.length === 0 && <div className="text-slate-400">No Vault secrets match current filter.</div>}
            </div>
          )}
        </div>
      )}

      {section === 'proxy' && (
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
            <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
              <input className="seaport-input" placeholder="Geo Region (e.g. ap-southeast-1)" value={pxGeoRegion} onChange={(e) => setPxGeoRegion(e.target.value)} />
              <select className="seaport-input" value={pxLBPolicy} onChange={(e) => setPxLBPolicy(e.target.value as 'first' | 'round_robin' | 'least_conn')}>
                <option value="first">Failover (first healthy)</option>
                <option value="round_robin">Round Robin</option>
                <option value="least_conn">Least Connections</option>
              </select>
              <input className="seaport-input" placeholder="Health Path (/healthz)" value={pxHealthPath} onChange={(e) => setPxHealthPath(e.target.value)} />
            </div>
            <input className="seaport-input" placeholder="Failover Upstreams (comma-separated, e.g. 10.0.2.5:8080)" value={pxFailoverAddrs} onChange={(e) => setPxFailoverAddrs(e.target.value)} />
            <button type="submit" className="seaport-btn-primary">Apply Route</button>
          </form>
          {routesQ.isLoading ? (
            <TableRowsSkeleton rows={3} cols={3} />
          ) : (
            <div className="space-y-1.5 text-xs">
              {visibleRoutes.map((r) => (
                <div key={r.id} className="flex flex-wrap items-center justify-between gap-2 rounded border border-slate-800 bg-slate-950/70 px-3 py-2 font-mono">
                  <div className="min-w-0 space-y-1">
                    <div className="truncate text-emerald-300">{(r.domains || []).join(', ')}</div>
                    <div className="flex flex-wrap items-center gap-1.5 text-[10px]">
                      {r.enable_tls && (
                        <span className="inline-flex items-center gap-1 rounded bg-emerald-500/15 px-1.5 py-0.5 text-emerald-300">
                          <ShieldCheck className="h-3 w-3" /> TLS ({r.challenge_type})
                        </span>
                      )}
                      <span className="rounded bg-slate-800 px-1.5 py-0.5 text-cyan-300">{r.driver}</span>
                      <span className="rounded bg-slate-800 px-1.5 py-0.5 text-slate-300">lb: {r.lb_policy || 'first'}</span>
                      <span className="rounded bg-slate-800 px-1.5 py-0.5 text-slate-300">geo: {r.geo_region || 'global'}</span>
                      {r.health_path && <span className="rounded bg-indigo-500/15 px-1.5 py-0.5 text-indigo-300">probe: {r.health_path}</span>}
                    </div>
                  </div>
                  <div className="flex items-center gap-2 shrink-0">
                    <span className="text-slate-400">{(r.upstream_addrs || []).join(', ')}</span>
                    <button
                      type="button"
                      onClick={() => void deleteProxyRoute(r.id, r.domains || [])}
                      className="text-rose-400 hover:text-rose-300"
                      title="Delete route"
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  </div>
                </div>
              ))}
              {visibleRoutes.length === 0 && <div className="text-slate-400">No reverse proxy routes configured.</div>}
            </div>
          )}
        </div>
      )}

      {section === 'gitops' && (
      <div className="grid grid-cols-1 gap-6 lg:grid-cols-2">
        <div className="seaport-card space-y-3 p-5">
          <div className="flex items-center gap-2 font-semibold"><GitBranch className="h-4 w-4 text-emerald-400" /> {t.projects.gitops}</div>
          <form onSubmit={saveGitOps} className="space-y-2 text-xs">
            <div className="grid grid-cols-2 gap-2">
              <select className="seaport-input" value={gitStackId} onChange={(e) => setGitStackId(e.target.value)}>
                {(stacksQ.data || []).filter((s) => !s.preview_of).map((s) => <option key={s.id} value={s.id}>{s.name}</option>)}
              </select>
              <select className="seaport-input" value={gitProvider} onChange={(e) => setGitProvider(e.target.value as 'github' | 'gitlab')}>
                <option value="github">GitHub Webhook</option>
                <option value="gitlab">GitLab Webhook</option>
              </select>
            </div>
            <input className="seaport-input" placeholder="https://github.com/org/repo" required value={gitRepo} onChange={(e) => setGitRepo(e.target.value)} />
            <div className="grid grid-cols-3 gap-2">
              <input className="seaport-input" placeholder="branch" value={gitBranch} onChange={(e) => setGitBranch(e.target.value)} />
              <input className="seaport-input" placeholder="watch paths" value={gitWatch} onChange={(e) => setGitWatch(e.target.value)} />
              <input className="seaport-input" placeholder="HMAC Secret (blank keeps the saved one)" value={gitSecret} onChange={(e) => setGitSecret(e.target.value)} />
            </div>
            <label className="flex items-start gap-2 rounded border border-slate-800 bg-slate-950/50 p-2">
              <input type="checkbox" className="mt-0.5" checked={gitPreview} onChange={(e) => setGitPreview(e.target.checked)} />
              <span>
                <span className="font-semibold text-slate-200">Pull request previews</span>
                <span className="block text-slate-400">
                  Each pull request from this repository runs as its own stack named <span className="font-mono">{'<stack>-pr-<number>'}</span>, with its own
                  volumes, networks and random host ports. It is removed when the pull request closes. Previews run unreviewed code: they get no Vault
                  secrets, and pull requests from forks are skipped.
                </span>
              </span>
            </label>
            {gitPreview && (
              <div className="space-y-1">
                <textarea
                  className="seaport-input h-20 font-mono"
                  placeholder={'Preview variables (.env lines), e.g.\nDATABASE_URL=postgres://preview-db/app'}
                  value={gitPreviewEnv}
                  onChange={(e) => setGitPreviewEnv(e.target.value)}
                />
                <div className="text-slate-400">
                  Added to every preview&apos;s .env. Stored encrypted and never shown again; leave blank to keep what is saved. Never put production secrets here.
                </div>
              </div>
            )}
            <button type="submit" className="seaport-btn-secondary">Save GitOps Webhook</button>
          </form>
          <div className="space-y-1.5 border-t border-slate-800 pt-2 text-xs">
            {visibleGitSources.map((g) => (
              <div key={g.id} className="space-y-1 rounded border border-slate-800 bg-slate-950/70 p-2.5">
                <div className="flex items-center justify-between gap-2">
                  <span className="truncate font-mono font-semibold text-slate-200">{g.repo_url}</span>
                  <div className="flex shrink-0 items-center gap-1.5">
                    <span className="rounded bg-slate-800 px-1.5 py-0.5 text-[10px] text-cyan-300">{g.provider}:{g.branch}</span>
                    <span
                      className={`rounded px-1.5 py-0.5 text-[10px] ${g.pr_preview_enabled ? 'bg-amber-500/15 text-amber-300' : 'bg-slate-800 text-slate-400'}`}
                      title={g.pr_preview_enabled ? (g.has_preview_env ? 'Pull request previews are on, with preview variables' : 'Pull request previews are on') : 'Pull request previews are off'}
                    >
                      PR previews {g.pr_preview_enabled ? 'on' : 'off'}
                    </span>
                    <button
                      type="button"
                      onClick={() => editGitSource(g)}
                      className="seaport-btn-secondary px-2 py-0.5 text-[10px]"
                      title="Load into the form to edit"
                    >
                      Edit
                    </button>
                    <button
                      type="button"
                      onClick={() => void syncGitSource(g.id, g.repo_url)}
                      className="seaport-btn-secondary px-2 py-0.5 text-[10px]"
                      title="Sync Now"
                    >
                      <RefreshCw className="h-3 w-3 text-emerald-400" /> Sync
                    </button>
                    <button
                      type="button"
                      onClick={() => void deleteGitSource(g.id, g.repo_url)}
                      className="text-rose-400 hover:text-rose-300"
                      title="Delete GitOps source"
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  </div>
                </div>
                <div className="flex items-center justify-between gap-2 font-mono text-[11px] text-slate-400">
                  <span className="truncate">POST {window.location.origin}/api/v1/webhooks/git/{g.stack_id}</span>
                  <button
                    type="button"
                    onClick={() => void copyWebhookURL(g.id, g.stack_id)}
                    className="seaport-btn-secondary shrink-0 px-2 py-0.5 text-[10px]"
                  >
                    {copiedWebhookId === g.id ? <Check className="h-3 w-3 text-emerald-400" /> : <Copy className="h-3 w-3" />}
                    {copiedWebhookId === g.id ? 'Copied' : 'Webhook'}
                  </button>
                </div>
              </div>
            ))}
            {visibleGitSources.length === 0 && <div className="text-slate-400">No GitOps webhook sources configured.</div>}
          </div>
        </div>

        <div className="seaport-card space-y-3 p-5">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="font-semibold">{t.projects.jobs}</div>
            <div className="flex flex-wrap items-center gap-2 text-[11px]">
              <div className="flex rounded-lg border border-slate-800 bg-slate-950/70 p-0.5">
                {(['all', 'queued', 'running', 'failed', 'completed'] as const).map((jf) => (
                  <button
                    key={jf}
                    type="button"
                    onClick={() => setJobStateFilter(jf)}
                    className={`rounded px-2 py-0.5 capitalize ${jobStateFilter === jf ? 'bg-cyan-500/20 text-cyan-200 font-semibold' : 'text-slate-400 hover:text-slate-200'}`}
                  >
                    {jf}
                  </button>
                ))}
              </div>
              <button
                type="button"
                onClick={() => setAutoRefreshJobs((v) => !v)}
                className={`rounded-lg border px-2.5 py-1 font-medium ${
                  autoRefreshJobs ? 'border-emerald-500/40 bg-emerald-500/15 text-emerald-300' : 'border-slate-700 bg-slate-900 text-slate-300'
                }`}
              >
                Auto-Refresh 5s: {autoRefreshJobs ? 'ON' : 'OFF'}
              </button>
            </div>
          </div>
          {jobsQ.isLoading ? (
            <TableRowsSkeleton rows={4} cols={3} />
          ) : (
            <div className="max-h-72 space-y-1.5 overflow-auto text-xs">
              {visibleJobs.map((j) => (
                <div key={j.id} className="space-y-1 rounded border border-slate-800 bg-slate-950/70 px-3 py-2 font-mono">
                  <div className="flex items-center justify-between gap-2">
                    <span>{j.job_type}</span>
                    <span className="text-slate-400">fifo={j.service_fifo_key}</span>
                    <div className="flex items-center gap-2">
                      <span className={`rounded px-2 py-0.5 tabular-nums ${
                        j.state === 'failed' || j.state === 'error'
                          ? 'bg-rose-500/15 text-rose-300'
                          : j.state === 'completed' || j.state === 'succeeded' || j.state === 'done'
                            ? 'bg-emerald-500/15 text-emerald-300'
                            : 'bg-slate-800 text-cyan-300'
                      }`}>{j.state} (try {j.attempt})</span>
                      {(j.state === 'queued' || j.state === 'running') && (
                        <button
                          type="button"
                          onClick={() => void cancelJob(j.id)}
                          className="text-rose-400 hover:text-rose-300"
                          title="Cancel job"
                        >
                          <XCircle className="h-3.5 w-3.5" />
                        </button>
                      )}
                      {(j.state === 'failed' || j.state === 'cancelled') && (
                        <button
                          type="button"
                          onClick={() => void retryJob(j.id)}
                          className="text-cyan-300 hover:text-cyan-200"
                          title="Retry job"
                        >
                          <RefreshCw className="h-3.5 w-3.5" />
                        </button>
                      )}
                    </div>
                  </div>
                  {j.last_error && <div className="text-[11px] text-rose-300">{j.last_error}</div>}
                </div>
              ))}
              {visibleJobs.length === 0 && <div className="text-slate-400">No queued or historical jobs match filter.</div>}
            </div>
          )}
        </div>
      </div>
      )}
    </div>
  );
}
