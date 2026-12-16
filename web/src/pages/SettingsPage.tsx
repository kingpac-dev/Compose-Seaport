import { useEffect, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Bell, Check, Copy, KeyRound, Search, Shield, Sparkles, Trash2, UploadCloud, Users, X } from 'lucide-react';
import { apiFetch, type AIDiagnosticsConfig, type APITokenItem, type OIDCConfig } from '../api/client';
import { copyToClipboard } from '../api/clipboard';
import { useConfirm } from '../components/ConfirmDialog';
import { StatCardsSkeleton, TableRowsSkeleton } from '../components/Skeleton';
import { useToast } from '../components/ToastProvider';
import { useDebouncedValue } from '../hooks/useDebouncedValue';
import { useI18n } from '../i18n';

function maskWebhookURL(raw: string): string {
  const s = raw.trim();
  if (!s) return '-';
  try {
    const u = new URL(s);
    const parts = u.pathname.split('/').filter(Boolean);
    const head = parts.length > 0 ? `/${parts[0]}` : '';
    const hasSecretTail = parts.length > 1 || Boolean(u.search);
    return `${u.origin}${head}${hasSecretTail ? '/••••' : ''}`;
  } catch {
    if (s.length <= 16) return '••••';
    return `${s.slice(0, 12)}••••${s.slice(-4)}`;
  }
}

function formatUptime(sec?: number): string {
  const s = Math.max(0, Math.floor(Number(sec ?? 0)));
  const d = Math.floor(s / 86400);
  const h = Math.floor((s % 86400) / 3600);
  const m = Math.floor((s % 3600) / 60);
  const rem = s % 60;
  if (d > 0) return `${d}d ${h}h ${m}m`;
  if (h > 0) return `${h}h ${m}m`;
  if (m > 0) return `${m}m ${rem}s`;
  return `${rem}s`;
}

interface Props {
  orgId: string;
}

interface RoleBindingRow {
  id: string;
  user_id: string;
  org_id: string;
  project_id: string;
  env_id: string;
  role: string;
}

export function SettingsPage({ orgId }: Props) {
  const { t } = useI18n();
  const toast = useToast();
  const confirm = useConfirm();
  const [section, setSection] = useState<'posture' | 'users' | 'security' | 'alerts' | 'audit'>('posture');

  const [newEmail, setNewEmail] = useState('');
  const [newPass, setNewPass] = useState('');
  const [newRole, setNewRole] = useState('developer');

  const [bindUserId, setBindUserId] = useState('');
  const [bindRole, setBindRole] = useState('developer');

  const [chKind, setChKind] = useState<'slack' | 'discord' | 'telegram' | 'webhook'>('slack');
  const [chName, setChName] = useState('');
  const [chURL, setChURL] = useState('');

  const [oidcEnabled, setOidcEnabled] = useState(false);
  const [oidcProvider, setOidcProvider] = useState('Keycloak');
  const [oidcIssuer, setOidcIssuer] = useState('');
  const [oidcClientId, setOidcClientId] = useState('');
  const [oidcClientSecret, setOidcClientSecret] = useState('');
  const [oidcRedirectURL, setOidcRedirectURL] = useState('');

  const [aiEnabled, setAiEnabled] = useState(false);
  const [aiProvider, setAiProvider] = useState<'ollama' | 'openai_compatible'>('ollama');
  const [aiBaseURL, setAiBaseURL] = useState('http://127.0.0.1:11434');
  const [aiModel, setAiModel] = useState('llama3.2');
  const [aiApiKey, setAiApiKey] = useState('');
  const [aiHasKey, setAiHasKey] = useState(false);

  const [upgradeCmd, setUpgradeCmd] = useState('');
  const [copiedUpgrade, setCopiedUpgrade] = useState(false);
  const [iacHCL, setIacHCL] = useState('');
  const [iacLoading, setIacLoading] = useState(false);
  const [copiedIac, setCopiedIac] = useState(false);
  const [copiedProm, setCopiedProm] = useState(false);

  const [curPass, setCurPass] = useState('');
  const [nextPass, setNextPass] = useState('');
  const [tokName, setTokName] = useState('');
  const [tokScope, setTokScope] = useState<'full' | 'read_only' | 'metrics_only'>('full');
  const [tokDays, setTokDays] = useState(90);
  const [mintedToken, setMintedToken] = useState('');
  const [copiedMintToken, setCopiedMintToken] = useState(false);
  const [auditActionFilter, setAuditActionFilter] = useState('');
  const debouncedAuditFilter = useDebouncedValue(auditActionFilter, 250);
  const [testingChannelId, setTestingChannelId] = useState('');

  const usersQ = useQuery({
    queryKey: ['users'],
    queryFn: () =>
      apiFetch<{
        users: Array<{ id: string; email: string; display_name: string; is_superadmin: boolean }>;
        bindings?: RoleBindingRow[];
      }>('/api/v1/users'),
    retry: false,
  });
  const oidcQ = useQuery({
    queryKey: ['oidc_settings'],
    queryFn: () => apiFetch<OIDCConfig>('/api/v1/settings/oidc'),
    retry: false,
  });
  const aiQ = useQuery({
    queryKey: ['ai_settings'],
    queryFn: () => apiFetch<AIDiagnosticsConfig>('/api/v1/settings/ai'),
    retry: false,
  });
  const auditQ = useQuery({
    queryKey: ['audit', orgId, debouncedAuditFilter],
    queryFn: () => {
      const qs = new URLSearchParams();
      if (orgId) qs.set('org_id', orgId);
      if (debouncedAuditFilter.trim()) qs.set('action', debouncedAuditFilter.trim());
      return apiFetch<Array<{ id: string; actor_email: string; actor_ip?: string; action: string; resource_type: string; resource_id?: string; diff_text: string; created_at: number }>>(
        `/api/v1/audit?${qs.toString()}`
      );
    },
    enabled: !!orgId,
  });
  const tokensQ = useQuery({
    queryKey: ['api_tokens'],
    queryFn: () => apiFetch<APITokenItem[]>('/api/v1/tokens'),
  });
  const sysStatusQ = useQuery({
    queryKey: ['system_status'],
    queryFn: () =>
      apiFetch<{
        version: string;
        go_version: string;
        os: string;
        arch: string;
        num_cpu: number;
        goroutines: number;
        heap_alloc_mb: number;
        sys_memory_mb: number;
        uptime_sec: number;
        db_driver: string;
        stacks_dir: string;
        kek_configured: boolean;
        connected_agents: number;
        counts: Record<string, number>;
      }>('/api/v1/system/status'),
    retry: false,
  });
  const postureQ = useQuery({
    queryKey: ['security_posture', orgId],
    queryFn: () =>
      apiFetch<{
        org_id: string;
        score: number;
        max_score: number;
        grade: string;
        checked_at: number;
        checks: Array<{
          id: string;
          title: string;
          status: 'pass' | 'warn' | 'fail' | string;
          earned: number;
          max: number;
          detail: string;
          remediation?: string;
        }>;
      }>(`/api/v1/security/posture?org_id=${encodeURIComponent(orgId)}`),
    enabled: !!orgId,
    retry: false,
  });
  const notifQ = useQuery({
    queryKey: ['notifications', orgId],
    queryFn: () =>
      apiFetch<Array<{ id: string; kind: string; name: string; target_url: string; enabled: boolean }>>(
        `/api/v1/notifications?org_id=${encodeURIComponent(orgId)}`
      ),
    enabled: !!orgId,
  });
  const swarmQ = useQuery({
    queryKey: ['swarm'],
    queryFn: () => apiFetch<{ enabled: boolean; live_restore_enabled: boolean; conflict_warning?: string }>('/api/v1/swarm/status'),
  });

  useEffect(() => {
    setIacHCL('');
  }, [orgId]);

  useEffect(() => {
    if (!oidcQ.data) return;
    setOidcEnabled(Boolean(oidcQ.data.enabled));
    setOidcProvider(oidcQ.data.provider_name || 'OIDC');
    setOidcIssuer(oidcQ.data.issuer_url || '');
    setOidcClientId(oidcQ.data.client_id || '');
    setOidcRedirectURL(oidcQ.data.redirect_url || `${window.location.origin}/api/v1/auth/oidc/callback`);
  }, [oidcQ.data]);

  useEffect(() => {
    if (!aiQ.data) return;
    setAiEnabled(Boolean(aiQ.data.enabled));
    const prov = aiQ.data.provider === 'openai_compatible' ? 'openai_compatible' : 'ollama';
    setAiProvider(prov);
    setAiBaseURL(aiQ.data.base_url || (prov === 'openai_compatible' ? 'https://api.openai.com/v1' : 'http://127.0.0.1:11434'));
    setAiModel(aiQ.data.model || 'llama3.2');
    setAiHasKey(Boolean(aiQ.data.has_api_key));
  }, [aiQ.data]);

  async function addUser(e: React.FormEvent) {
    e.preventDefault();
    try {
      await apiFetch('/api/v1/users', {
        method: 'POST',
        body: JSON.stringify({ email: newEmail, display_name: newEmail.split('@')[0], password: newPass, org_id: orgId, role: newRole }),
      });
      setNewEmail('');
      setNewPass('');
      toast.success('User created and role binding applied.');
      void usersQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to create user');
    }
  }

  async function assignRoleBinding(e: React.FormEvent) {
    e.preventDefault();
    const uid = bindUserId || usersQ.data?.users?.[0]?.id;
    if (!uid) return;
    try {
      await apiFetch('/api/v1/rbac/bindings', {
        method: 'POST',
        body: JSON.stringify({
          user_id: uid,
          org_id: orgId || '*',
          project_id: '*',
          env_id: '*',
          role: bindRole,
        }),
      });
      toast.success('RBAC role binding updated.');
      void usersQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to update RBAC binding');
    }
  }

  async function revokeRoleBinding(bindingId: string, role: string) {
    const ok = await confirm({
      title: `Revoke RBAC binding (${role})?`,
      description: 'The user will immediately lose permissions granted by this role binding.',
      confirmLabel: 'Revoke Binding',
      tone: 'danger',
    });
    if (!ok) return;
    try {
      await apiFetch(`/api/v1/rbac/bindings/${encodeURIComponent(bindingId)}`, { method: 'DELETE' });
      toast.success(`Revoked RBAC role binding (${role}).`);
      void usersQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to revoke RBAC binding');
    }
  }

  async function toggleNotif(id: string, nextEnabled: boolean) {
    try {
      await apiFetch(`/api/v1/notifications/${encodeURIComponent(id)}`, {
        method: 'PATCH',
        body: JSON.stringify({ enabled: nextEnabled }),
      });
      toast.success(`Notification channel ${nextEnabled ? 'enabled' : 'paused'}.`);
      void notifQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to toggle notification channel');
    }
  }

  async function saveOIDC(e: React.FormEvent) {
    e.preventDefault();
    try {
      await apiFetch('/api/v1/settings/oidc', {
        method: 'POST',
        body: JSON.stringify({
          enabled: oidcEnabled,
          provider_name: oidcProvider,
          issuer_url: oidcIssuer,
          client_id: oidcClientId,
          client_secret: oidcClientSecret,
          redirect_url: oidcRedirectURL,
        }),
      });
      setOidcClientSecret('');
      toast.success('OIDC configuration saved and persisted.');
      void oidcQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to configure OIDC');
    }
  }

  async function saveAI(e: React.FormEvent) {
    e.preventDefault();
    try {
      await apiFetch('/api/v1/settings/ai', {
        method: 'POST',
        body: JSON.stringify({
          enabled: aiEnabled,
          provider: aiProvider,
          base_url: aiBaseURL,
          model: aiModel,
          api_key: aiApiKey,
        }),
      });
      setAiApiKey('');
      toast.success('AI Diagnostics configuration saved (API key encrypted in Envelope Vault).');
      void aiQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to save AI Diagnostics configuration');
    }
  }

  async function addNotif(e: React.FormEvent) {
    e.preventDefault();
    try {
      await apiFetch('/api/v1/notifications', {
        method: 'POST',
        body: JSON.stringify({ org_id: orgId, kind: chKind, name: chName, target_url: chURL }),
      });
      setChName('');
      setChURL('');
      toast.success('Alert channel saved.');
      void notifQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to save notification channel');
    }
  }

  async function deleteNotif(id: string, label: string) {
    const ok = await confirm({
      title: `Delete notification channel "${label}"?`,
      description: 'Alert dispatches to this webhook will stop immediately.',
      confirmLabel: 'Delete Channel',
      tone: 'danger',
    });
    if (!ok) return;
    try {
      await apiFetch(`/api/v1/notifications/${encodeURIComponent(id)}?org_id=${encodeURIComponent(orgId)}`, { method: 'DELETE' });
      toast.success(`Deleted notification channel "${label}".`);
      void notifQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to delete notification channel');
    }
  }

  async function checkUpgrade() {
    try {
      const res = await apiFetch<{ command: string; note: string }>('/api/v1/upgrade/check', {
        method: 'POST',
        body: JSON.stringify({ target_tag: 'latest' }),
      });
      setUpgradeCmd(`${res.command}\n# ${res.note}`);
      setCopiedUpgrade(false);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to generate upgrade command');
    }
  }

  async function copyUpgradeCmd() {
    if (!upgradeCmd) return;
    const ok = await copyToClipboard(upgradeCmd);
    if (ok) {
      setCopiedUpgrade(true);
      setTimeout(() => setCopiedUpgrade(false), 2000);
    } else {
      toast.error('Clipboard copy failed — copy the command manually.');
    }
  }

  async function changePassword(e: React.FormEvent) {
    e.preventDefault();
    try {
      await apiFetch('/api/v1/auth/change-password', {
        method: 'POST',
        body: JSON.stringify({ current_password: curPass, new_password: nextPass }),
      });
      setCurPass('');
      setNextPass('');
      toast.success('Your account password has been updated.');
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to change password');
    }
  }

  async function deleteUser(id: string, email: string) {
    const ok = await confirm({
      title: `Delete user "${email}"?`,
      description: 'All API tokens and RBAC role bindings for this user will be revoked permanently.',
      confirmLabel: 'Delete User',
      tone: 'danger',
    });
    if (!ok) return;
    try {
      await apiFetch(`/api/v1/users/${encodeURIComponent(id)}`, { method: 'DELETE' });
      if (bindUserId === id) setBindUserId('');
      toast.success(`Deleted user "${email}".`);
      void usersQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to delete user');
    }
  }

  async function mintToken(e: React.FormEvent) {
    e.preventDefault();
    try {
      const res = await apiFetch<{ token: string }>('/api/v1/tokens', {
        method: 'POST',
        body: JSON.stringify({ name: tokName.trim(), scope: tokScope, expires_in_days: Number(tokDays) || 90 }),
      });
      setMintedToken(res.token);
      setCopiedMintToken(false);
      setTokName('');
      toast.success('Personal Access Token created. Copy it now — it will not be shown again.');
      void tokensQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to create API token');
    }
  }

  async function revokeToken(id: string, name: string) {
    const ok = await confirm({
      title: `Revoke API token "${name}"?`,
      description: 'Integrations and CI pipelines using this token will immediately receive HTTP 401.',
      confirmLabel: 'Revoke Token',
      tone: 'danger',
    });
    if (!ok) return;
    try {
      await apiFetch(`/api/v1/tokens/${encodeURIComponent(id)}`, { method: 'DELETE' });
      toast.success(`Revoked token "${name}".`);
      void tokensQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to revoke API token');
    }
  }

  async function testNotif(id: string, name: string) {
    setTestingChannelId(id);
    try {
      await apiFetch(`/api/v1/notifications/${encodeURIComponent(id)}/test?org_id=${encodeURIComponent(orgId)}`, { method: 'POST' });
      toast.success(`Test ping delivered to "${name}".`);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : `Test ping failed for "${name}"`);
    } finally {
      setTestingChannelId('');
    }
  }

  async function exportAuditCSV() {
    try {
      const token = localStorage.getItem('seaport_token');
      const qs = new URLSearchParams({ format: 'csv' });
      if (orgId) qs.set('org_id', orgId);
      if (debouncedAuditFilter.trim()) qs.set('action', debouncedAuditFilter.trim());
      const resp = await fetch(`/api/v1/audit?${qs.toString()}`, {
        credentials: 'include',
        headers: token ? { Authorization: `Bearer ${token}` } : {},
      });
      if (!resp.ok) throw new Error(`HTTP ${resp.status}: failed to export CSV`);
      const text = await resp.text();
      const blob = new Blob([text], { type: 'text/csv;charset=utf-8' });
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = 'seaport-audit.csv';
      document.body.appendChild(a);
      a.click();
      a.remove();
      URL.revokeObjectURL(url);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to export audit CSV');
    }
  }

  async function fetchIaCHCL(): Promise<string> {
    setIacLoading(true);
    try {
      const token = localStorage.getItem('seaport_token');
      const qs = orgId ? `?org_id=${encodeURIComponent(orgId)}` : '';
      const resp = await fetch(`/api/v1/iac/export${qs}`, {
        credentials: 'include',
        headers: token ? { Authorization: `Bearer ${token}` } : {},
      });
      if (!resp.ok) {
        throw new Error(`HTTP ${resp.status}: failed to export HCL`);
      }
      const text = await resp.text();
      setIacHCL(text);
      return text;
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to export OpenTofu/Terraform HCL');
      return '';
    } finally {
      setIacLoading(false);
    }
  }

  async function downloadIaCHCL() {
    const text = iacHCL || (await fetchIaCHCL());
    if (!text) return;
    const blob = new Blob([text], { type: 'text/plain;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `seaport-${orgId ? orgId.slice(0, 8) : 'org'}.tf`;
    document.body.appendChild(a);
    a.click();
    a.remove();
    URL.revokeObjectURL(url);
  }

  async function downloadOrgSnapshot() {
    if (!orgId) return;
    try {
      const snap = await apiFetch<{ organization?: { slug?: string } }>(
        `/api/v1/orgs/${encodeURIComponent(orgId)}/snapshot`
      );
      const slug = snap.organization?.slug || orgId.slice(0, 8);
      const blob = new Blob([JSON.stringify(snap, null, 2)], { type: 'application/json' });
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = `seaport-org-${slug}-snapshot.json`;
      document.body.appendChild(a);
      a.click();
      a.remove();
      URL.revokeObjectURL(url);
      toast.success(`Exported sanitized control-plane snapshot seaport-org-${slug}-snapshot.json.`);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to export organization snapshot');
    }
  }

  const promScrapeSnippet = [
    'scrape_configs:',
    '  - job_name: compose-seaport',
    '    metrics_path: /api/v1/metrics',
    '    authorization:',
    '      type: Bearer',
    '      credentials: "<SEAPORT_ADMIN_JWT_OR_SERVICE_TOKEN>"',
    '    static_configs:',
    `      - targets: ["${window.location.host}"]`,
  ].join('\n');

  const users = usersQ.data?.users || [];
  const bindings = usersQ.data?.bindings || [];

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h2 className="text-xl font-bold">{t.settings.title}</h2>
      </div>

      <div className="flex flex-wrap gap-2 border-b border-slate-800 pb-3 text-xs">
        {([
          { id: 'posture', label: 'Posture & Runtime' },
          { id: 'users', label: 'Users & RBAC' },
          { id: 'security', label: 'Security, SSO & Tokens' },
          { id: 'alerts', label: 'Alerts & AI' },
          { id: 'audit', label: 'Audit, IaC & Upgrade' },
        ] as const).map((tb) => (
          <button
            key={tb.id}
            type="button"
            onClick={() => setSection(tb.id)}
            className={`rounded-lg px-3.5 py-2 font-semibold transition ${
              section === tb.id ? 'bg-cyan-500 text-slate-950' : 'bg-slate-800/80 text-slate-300 hover:bg-slate-800'
            }`}
          >
            {tb.label}
          </button>
        ))}
      </div>

      {section === 'posture' && orgId && (
        <div className="seaport-card space-y-4 p-5 text-xs">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2 text-sm font-semibold">
              <Shield className="h-4 w-4 text-emerald-400" /> Security &amp; Compliance Posture Scorecard
            </div>
            <div className="flex items-center gap-2">
              {postureQ.data && (
                <span className={`rounded-full px-3 py-1 font-mono font-bold ${
                  postureQ.data.score >= 80
                    ? 'bg-emerald-500/15 text-emerald-300'
                    : postureQ.data.score >= 60
                      ? 'bg-amber-500/15 text-amber-300'
                      : 'bg-rose-500/15 text-rose-300'
                }`}>
                  Grade {postureQ.data.grade} • {postureQ.data.score} / {postureQ.data.max_score}
                </span>
              )}
              <button type="button" onClick={() => void postureQ.refetch()} className="seaport-btn-secondary py-1 text-[11px]">
                Re-run Audit
              </button>
            </div>
          </div>
          {postureQ.isError ? (
            <div className="rounded border border-amber-500/30 bg-amber-500/10 p-3 text-amber-200">
              Admin permission (org_admin or superadmin) required to inspect organization security posture.
            </div>
          ) : postureQ.data ? (
            <div className="grid grid-cols-1 gap-2.5 md:grid-cols-2 lg:grid-cols-4">
              {postureQ.data.checks.map((chk) => (
                <div key={chk.id} className="space-y-1 rounded-lg border border-slate-800 bg-slate-950/70 p-3">
                  <div className="flex items-center justify-between gap-2">
                    <span className="font-semibold text-slate-200">{chk.title}</span>
                    <span className={`rounded px-1.5 py-0.5 font-mono text-[10px] uppercase ${
                      chk.status === 'pass'
                        ? 'bg-emerald-500/15 text-emerald-300'
                        : chk.status === 'warn'
                          ? 'bg-amber-500/15 text-amber-300'
                          : 'bg-rose-500/15 text-rose-300'
                    }`}>
                      {chk.status} ({chk.earned}/{chk.max})
                    </span>
                  </div>
                  <div className="text-[11px] text-slate-400">{chk.detail}</div>
                  {chk.remediation && <div className="text-[11px] text-cyan-300">{chk.remediation}</div>}
                </div>
              ))}
            </div>
          ) : (
            <div className="text-slate-500">Auditing security posture...</div>
          )}
        </div>
      )}

      {section === 'users' && (
        <div className="seaport-card space-y-4 p-5 text-xs">
          <div className="flex items-center gap-2 text-sm font-semibold"><Users className="h-4 w-4 text-cyan-400" /> {t.settings.users}</div>
          {usersQ.isError ? (
            <div className="rounded border border-amber-500/30 bg-amber-500/10 p-3 text-amber-200">
              {usersQ.error instanceof Error && /superadmin|forbidden|403/i.test(usersQ.error.message)
                ? 'Superadmin permission required to manage users and global RBAC bindings.'
                : usersQ.error instanceof Error
                ? usersQ.error.message
                : 'Unable to load users.'}
            </div>
          ) : usersQ.isLoading ? (
            <TableRowsSkeleton rows={4} cols={3} />
          ) : (
            <>
              <form onSubmit={addUser} className="grid grid-cols-1 gap-2 sm:grid-cols-4">
                <input className="seaport-input" type="email" placeholder="dev@org.com" required value={newEmail} onChange={(e) => setNewEmail(e.target.value)} />
                <input className="seaport-input" type="password" minLength={8} placeholder="Password" required value={newPass} onChange={(e) => setNewPass(e.target.value)} />
                <select className="seaport-input" value={newRole} onChange={(e) => setNewRole(e.target.value)}>
                  <option value="org_admin">org_admin</option>
                  <option value="developer">developer</option>
                  <option value="viewer">viewer</option>
                </select>
                <button type="submit" className="seaport-btn-primary">Add User</button>
              </form>

              <form onSubmit={assignRoleBinding} className="grid grid-cols-1 gap-2 border-t border-slate-800 pt-3 sm:grid-cols-3">
                <select className="seaport-input" value={bindUserId || users[0]?.id || ''} onChange={(e) => setBindUserId(e.target.value)}>
                  {users.map((u) => <option key={u.id} value={u.id}>{u.email}</option>)}
                </select>
                <select className="seaport-input" value={bindRole} onChange={(e) => setBindRole(e.target.value)}>
                  <option value="superadmin">superadmin</option>
                  <option value="org_admin">org_admin</option>
                  <option value="developer">developer</option>
                  <option value="viewer">viewer</option>
                </select>
                <button type="submit" disabled={users.length === 0} className="seaport-btn-secondary disabled:opacity-50">Assign Org Role</button>
              </form>

              <div className="space-y-1.5">
                {users.map((u) => {
                  const userBindings = bindings.filter((b) => b.user_id === u.id);
                  return (
                    <div key={u.id} className="flex flex-wrap items-center justify-between gap-2 rounded border border-slate-800 bg-slate-950/70 px-3 py-2">
                      <span>{u.email}</span>
                      <div className="flex flex-wrap items-center gap-1.5">
                        {userBindings.map((b) => (
                          <span key={b.id} className="inline-flex items-center gap-1 rounded bg-slate-800 px-2 py-0.5 text-[10px] text-slate-300">
                            {b.role} ({b.org_id === '*' ? 'global' : b.org_id.slice(0, 8)})
                            <button
                              type="button"
                              onClick={() => void revokeRoleBinding(b.id, b.role)}
                              className="text-slate-400 hover:text-rose-400"
                              title="Revoke RBAC binding"
                            >
                              ×
                            </button>
                          </span>
                        ))}
                        <span className="text-cyan-300">{u.is_superadmin ? 'superadmin' : 'scoped'}</span>
                        <button
                          type="button"
                          onClick={() => deleteUser(u.id, u.email)}
                          className="text-rose-400 hover:text-rose-300"
                          title="Delete user"
                        >
                          <Trash2 className="h-3.5 w-3.5" />
                        </button>
                      </div>
                    </div>
                  );
                })}
              </div>
            </>
          )}
        </div>
      )}

      {section === 'alerts' && (
        <div className="space-y-6">
        <div className="seaport-card space-y-4 p-5 text-xs">
          <div className="flex items-center gap-2 text-sm font-semibold"><Bell className="h-4 w-4 text-amber-400" /> {t.settings.notifications}</div>
          <form onSubmit={addNotif} className="grid grid-cols-1 gap-2 sm:grid-cols-4">
            <select className="seaport-input" value={chKind} onChange={(e) => setChKind(e.target.value as 'slack' | 'discord' | 'telegram' | 'webhook')}>
              <option value="slack">Slack</option>
              <option value="discord">Discord</option>
              <option value="telegram">Telegram</option>
              <option value="webhook">Webhook</option>
            </select>
            <input className="seaport-input" placeholder="Ops Alerts" required value={chName} onChange={(e) => setChName(e.target.value)} />
            <input className="seaport-input" placeholder="https://hooks.slack.com/..." required value={chURL} onChange={(e) => setChURL(e.target.value)} />
            <button type="submit" className="seaport-btn-primary">Save</button>
          </form>
          <div className="space-y-1.5">
            {(notifQ.data || []).map((c) => (
              <div key={c.id} className="flex flex-wrap items-center justify-between gap-2 rounded border border-slate-800 bg-slate-950/70 px-3 py-2 font-mono">
                <span>[{c.kind}] {c.name}</span>
                <div className="flex items-center gap-2">
                  <span className="max-w-[220px] truncate text-slate-400" title="Webhook endpoint secret segments masked">
                    {maskWebhookURL(c.target_url)}
                  </span>
                  <button
                    type="button"
                    onClick={() => void toggleNotif(c.id, !c.enabled)}
                    className={`rounded border px-2 py-0.5 text-[10px] font-semibold ${
                      c.enabled
                        ? 'border-emerald-500/30 bg-emerald-500/10 text-emerald-300'
                        : 'border-slate-700 bg-slate-800 text-slate-400'
                    }`}
                  >
                    {c.enabled ? 'Active' : 'Paused'}
                  </button>
                  <button
                    type="button"
                    disabled={testingChannelId === c.id}
                    onClick={() => testNotif(c.id, c.name)}
                    className="seaport-btn-secondary px-2 py-0.5 text-[10px] text-cyan-300 disabled:opacity-50"
                  >
                    {testingChannelId === c.id ? '...' : 'Test'}
                  </button>
                  <button
                    type="button"
                    onClick={() => deleteNotif(c.id, c.name)}
                    className="text-rose-400 hover:text-rose-300"
                    title="Delete channel"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </div>
              </div>
            ))}
          </div>
        </div>
        <div className="seaport-card space-y-4 p-5 text-xs">
          <div className="flex items-center gap-2 text-sm font-semibold"><Sparkles className="h-4 w-4 text-cyan-400" /> AI-Assisted Failure Diagnostics (Ollama / OpenAI)</div>
          <div className="rounded border border-cyan-500/20 bg-cyan-500/5 px-3 py-2 text-[11px] text-slate-300">
            Privacy Guard: All Vault secrets, passwords, and bearer tokens are automatically redacted before deterministic signatures or external LLM requests leave the Control Plane.
          </div>
          {aiQ.isError ? (
            <div className="rounded border border-amber-500/30 bg-amber-500/10 p-3 text-amber-200">
              Superadmin permission required to inspect or modify AI diagnostics settings.
            </div>
          ) : (
            <form onSubmit={saveAI} className="grid grid-cols-1 gap-3 sm:grid-cols-4">
              <label className="flex items-center gap-2 sm:col-span-4 text-slate-300">
                <input type="checkbox" checked={aiEnabled} onChange={(e) => setAiEnabled(e.target.checked)} />
                Enable optional LLM root-cause enhancement (deterministic analyzer always runs)
              </label>
              <select
                className="seaport-input"
                value={aiProvider}
                onChange={(e) => setAiProvider(e.target.value as 'ollama' | 'openai_compatible')}
              >
                <option value="ollama">Ollama (Local / Private LAN)</option>
                <option value="openai_compatible">OpenAI-Compatible API</option>
              </select>
              <input
                className="seaport-input sm:col-span-2"
                placeholder="Base URL (e.g. http://127.0.0.1:11434 or https://api.openai.com/v1)"
                value={aiBaseURL}
                onChange={(e) => setAiBaseURL(e.target.value)}
              />
              <input
                className="seaport-input"
                placeholder="Model (e.g. llama3.2, gpt-4o-mini)"
                value={aiModel}
                onChange={(e) => setAiModel(e.target.value)}
              />
              <input
                className="seaport-input sm:col-span-3"
                type="password"
                placeholder={aiHasKey ? 'API Key configured in Vault (leave blank to keep existing)' : 'Optional API Key (encrypted in Envelope Vault)'}
                value={aiApiKey}
                onChange={(e) => setAiApiKey(e.target.value)}
              />
              <div>
                <button type="submit" className="seaport-btn-primary w-full">Save AI Settings</button>
              </div>
            </form>
          )}
        </div>
        </div>
      )}

      {section === 'security' && (
      <div className="space-y-6">
      <div className="grid grid-cols-1 gap-6 lg:grid-cols-2">
        <div className="seaport-card space-y-4 p-5 text-xs">
          <div className="flex items-center gap-2 text-sm font-semibold"><KeyRound className="h-4 w-4 text-emerald-400" /> API Access Tokens (CI/CD, Prometheus &amp; OpenTofu)</div>
          <form onSubmit={mintToken} className="grid grid-cols-1 gap-2 sm:grid-cols-4">
            <input className="seaport-input sm:col-span-2" placeholder="Token Name (e.g. prometheus-scraper)" required value={tokName} onChange={(e) => setTokName(e.target.value)} />
            <select className="seaport-input" value={tokScope} onChange={(e) => setTokScope(e.target.value as 'full' | 'read_only' | 'metrics_only')}>
              <option value="full">full</option>
              <option value="read_only">read_only</option>
              <option value="metrics_only">metrics_only</option>
            </select>
            <div className="flex gap-1.5">
              <input type="number" min={1} max={3650} className="seaport-input w-20" title="Expiry (days)" value={tokDays} onChange={(e) => setTokDays(Number(e.target.value))} />
              <button type="submit" className="seaport-btn-primary flex-1">Mint</button>
            </div>
          </form>
          {mintedToken && (
            <div className="space-y-1.5 rounded border border-emerald-500/40 bg-emerald-500/10 p-3">
              <div className="flex items-center justify-between text-emerald-200">
                <span className="font-semibold">One-Time Token (copy now):</span>
                <button
                  type="button"
                  onClick={async () => {
                    const ok = await copyToClipboard(mintedToken);
                    if (ok) {
                      setCopiedMintToken(true);
                      setTimeout(() => setCopiedMintToken(false), 2000);
                    }
                  }}
                  className="seaport-btn-secondary py-1 text-[10px]"
                >
                  {copiedMintToken ? <Check className="h-3 w-3 text-emerald-400" /> : <Copy className="h-3 w-3" />}
                  {copiedMintToken ? 'Copied' : 'Copy'}
                </button>
              </div>
              <pre className="overflow-auto font-mono text-[11px] text-emerald-300">{mintedToken}</pre>
            </div>
          )}
          <div className="space-y-1.5">
            {(tokensQ.data || []).map((tk) => (
              <div key={tk.id} className="flex flex-wrap items-center justify-between gap-2 rounded border border-slate-800 bg-slate-950/70 px-3 py-2">
                <div>
                  <span className="font-semibold text-slate-200">{tk.name}</span>
                  <span className="ml-2 font-mono text-slate-400">{tk.token_prefix}...</span>
                </div>
                <div className="flex items-center gap-2">
                  <span className="rounded bg-slate-800 px-2 py-0.5 text-[10px] text-cyan-300">{tk.scope}</span>
                  <button type="button" onClick={() => revokeToken(tk.id, tk.name)} className="text-rose-400 hover:text-rose-300" title="Revoke token">
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </div>
              </div>
            ))}
            {(tokensQ.data || []).length === 0 && <div className="text-slate-500">No Personal Access Tokens created yet.</div>}
          </div>
        </div>

        <div className="seaport-card space-y-4 p-5 text-xs">
          <div className="flex items-center gap-2 text-sm font-semibold"><KeyRound className="h-4 w-4 text-cyan-400" /> Account Security — Change My Password</div>
          <form onSubmit={changePassword} className="space-y-2.5">
            <input className="seaport-input" type="password" required placeholder="Current Password" value={curPass} onChange={(e) => setCurPass(e.target.value)} />
            <input className="seaport-input" type="password" minLength={8} required placeholder="New Password (min 8 chars)" value={nextPass} onChange={(e) => setNextPass(e.target.value)} />
            <button type="submit" className="seaport-btn-primary">Update Password</button>
          </form>
        </div>
      </div>

      <div className="seaport-card space-y-4 p-5 text-xs">
        <div className="flex items-center gap-2 text-sm font-semibold"><KeyRound className="h-4 w-4 text-indigo-400" /> {t.settings.oidc}</div>
        {oidcQ.isError ? (
          <div className="rounded border border-amber-500/30 bg-amber-500/10 p-3 text-amber-200">
            Superadmin permission required to inspect or modify OIDC / SSO settings.
          </div>
        ) : (
          <form onSubmit={saveOIDC} className="grid grid-cols-1 gap-3 sm:grid-cols-3">
            <label className="flex items-center gap-2 sm:col-span-3 text-slate-300">
              <input type="checkbox" checked={oidcEnabled} onChange={(e) => setOidcEnabled(e.target.checked)} />
              Enable OIDC / SSO login on Login screen
            </label>
            <input className="seaport-input" placeholder="Provider Name (e.g. Keycloak)" value={oidcProvider} onChange={(e) => setOidcProvider(e.target.value)} />
            <input className="seaport-input" placeholder="Issuer URL (https://idp.example.com/realms/main)" value={oidcIssuer} onChange={(e) => setOidcIssuer(e.target.value)} />
            <input className="seaport-input" placeholder="Client ID" value={oidcClientId} onChange={(e) => setOidcClientId(e.target.value)} />
            <input className="seaport-input" type="password" placeholder="Client Secret (leave blank to keep)" value={oidcClientSecret} onChange={(e) => setOidcClientSecret(e.target.value)} />
            <input className="seaport-input sm:col-span-2" placeholder="Redirect URL" value={oidcRedirectURL} onChange={(e) => setOidcRedirectURL(e.target.value)} />
            <div>
              <button type="submit" className="seaport-btn-primary">Save OIDC Configuration</button>
            </div>
          </form>
        )}
      </div>
      </div>
      )}

      {section === 'audit' && (
      <div className="space-y-6">
      <div className="grid grid-cols-1 gap-6 lg:grid-cols-2">
        <div className="seaport-card space-y-3 p-5 text-xs">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-2 text-sm font-semibold"><Shield className="h-4 w-4 text-emerald-400" /> {t.settings.audit}</div>
            <div className="flex items-center gap-2">
              <div className="relative">
                <Search className="pointer-events-none absolute left-2 top-1.5 h-3 w-3 text-slate-400" />
                <input
                  data-seaport-search
                  className="seaport-input w-40 py-1 pl-6 pr-6 text-[11px]"
                  placeholder="Filter action..."
                  value={auditActionFilter}
                  onChange={(e) => setAuditActionFilter(e.target.value)}
                />
                {auditActionFilter && (
                  <button
                    type="button"
                    onClick={() => setAuditActionFilter('')}
                    className="absolute right-1.5 top-1 text-slate-400 hover:text-slate-200"
                    aria-label="Clear filter"
                  >
                    <X className="h-3 w-3" />
                  </button>
                )}
              </div>
              <button type="button" onClick={() => void exportAuditCSV()} className="seaport-btn-secondary py-1 text-[11px]">
                Export CSV
              </button>
            </div>
          </div>
          {auditQ.isLoading ? (
            <TableRowsSkeleton rows={4} cols={2} />
          ) : (
            <div className="max-h-64 space-y-2 overflow-auto">
              {(auditQ.data || []).map((a) => (
                <div key={a.id} className="rounded border border-slate-800 bg-slate-950/70 p-2.5">
                  <div className="flex flex-wrap justify-between gap-2 font-semibold">
                    <span className="text-cyan-300">
                      {a.action} <span className="font-normal text-slate-400">[{a.resource_type}]</span>
                    </span>
                    <span className="tabular-nums text-slate-400">
                      {a.actor_email}{a.actor_ip ? ` @ ${a.actor_ip}` : ''} • {a.created_at ? new Date(a.created_at).toLocaleString() : '-'}
                    </span>
                  </div>
                  {a.diff_text && <pre className="mt-1.5 overflow-auto font-mono text-[11px] text-slate-300">{a.diff_text}</pre>}
                </div>
              ))}
            </div>
          )}
        </div>

        <div className="seaport-card space-y-4 p-5 text-xs">
          <div className="flex items-center gap-2 text-sm font-semibold"><UploadCloud className="h-4 w-4 text-cyan-400" /> {t.settings.upgrade} & Swarm</div>
          <div className="rounded border border-slate-800 bg-slate-950/70 p-3">
            Swarm Mode: {swarmQ.data?.enabled ? 'Active' : 'Standalone Compose (Default)'} | live-restore: {String(swarmQ.data?.live_restore_enabled ?? false)}
            {swarmQ.data?.conflict_warning && <div className="mt-1 text-rose-400">{swarmQ.data.conflict_warning}</div>}
          </div>
          <button type="button" onClick={checkUpgrade} className="seaport-btn-secondary">Prepare Zero-Interrupt Self-Upgrade</button>
          {upgradeCmd && (
            <div className="space-y-2 rounded border border-slate-800 bg-slate-950 p-3">
              <div className="flex justify-end">
                <button type="button" onClick={copyUpgradeCmd} className="seaport-btn-secondary py-1 text-[11px]">
                  {copiedUpgrade ? <Check className="h-3 w-3 text-emerald-400" /> : <Copy className="h-3 w-3" />}
                  {copiedUpgrade ? 'Copied' : 'Copy'}
                </button>
              </div>
              <pre className="overflow-auto font-mono text-emerald-300">{upgradeCmd}</pre>
            </div>
          )}
        </div>
      </div>

      <div className="seaport-card space-y-4 p-5 text-xs">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2 text-sm font-semibold">
            <Shield className="h-4 w-4 text-emerald-400" /> Infrastructure-as-Code (OpenTofu / Terraform HCL) &amp; Prometheus Metrics
          </div>
          <div className="flex flex-wrap gap-2">
            <button type="button" onClick={() => void fetchIaCHCL()} disabled={iacLoading} className="seaport-btn-secondary">
              {iacLoading ? 'Generating...' : 'Preview HCL (.tf)'}
            </button>
            <button type="button" onClick={() => void downloadIaCHCL()} disabled={iacLoading} className="seaport-btn-primary">
              Download .tf
            </button>
            <button type="button" onClick={() => void downloadOrgSnapshot()} disabled={!orgId} className="seaport-btn-secondary disabled:opacity-50">
              Download Org Snapshot (.json)
            </button>
          </div>
        </div>
        <div className="text-slate-400">
          Export your Organization, Projects, Environments, Endpoints, Registries (without plaintext Vault secrets), and Geo-Failover Proxy Routes cleanly as reproducible HCL.
        </div>
        {iacHCL && (
          <div className="space-y-2 rounded border border-slate-800 bg-slate-950 p-3">
            <div className="flex justify-end">
              <button
                type="button"
                onClick={async () => {
                  const ok = await copyToClipboard(iacHCL);
                  if (ok) {
                    setCopiedIac(true);
                    setTimeout(() => setCopiedIac(false), 2000);
                  }
                }}
                className="seaport-btn-secondary py-1 text-[11px]"
              >
                {copiedIac ? <Check className="h-3 w-3 text-emerald-400" /> : <Copy className="h-3 w-3" />}
                {copiedIac ? 'Copied HCL' : 'Copy HCL'}
              </button>
            </div>
            <pre className="max-h-72 overflow-auto font-mono text-[11px] text-emerald-300">{iacHCL}</pre>
          </div>
        )}
        <div className="space-y-2 border-t border-slate-800 pt-3">
          <div className="flex items-center justify-between">
            <span className="font-semibold text-slate-300">Prometheus Scrape Config (/api/v1/metrics)</span>
            <button
              type="button"
              onClick={async () => {
                const ok = await copyToClipboard(promScrapeSnippet);
                if (ok) {
                  setCopiedProm(true);
                  setTimeout(() => setCopiedProm(false), 2000);
                }
              }}
              className="seaport-btn-secondary py-1 text-[11px]"
            >
              {copiedProm ? <Check className="h-3 w-3 text-emerald-400" /> : <Copy className="h-3 w-3" />}
              {copiedProm ? 'Copied' : 'Copy Scrape YAML'}
            </button>
          </div>
          <pre className="overflow-auto rounded border border-slate-800 bg-slate-950 p-3 font-mono text-[11px] text-cyan-300">{promScrapeSnippet}</pre>
        </div>
      </div>

      </div>
      )}

      {section === 'posture' && (
      <div className="seaport-card space-y-4 p-5 text-xs">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2 text-sm font-semibold">
            <Shield className="h-4 w-4 text-cyan-400" /> Control Plane Runtime &amp; System Footprint
          </div>
          <button type="button" onClick={() => void sysStatusQ.refetch()} className="seaport-btn-secondary py-1 text-[11px]">
            Refresh Status
          </button>
        </div>
        {sysStatusQ.isError ? (
          <div className="rounded border border-amber-500/30 bg-amber-500/10 p-3 text-amber-200">
            Admin permission (org_admin or superadmin) required to inspect Control Plane runtime metrics.
          </div>
        ) : sysStatusQ.data ? (
          <div className="space-y-3">
            <div className="grid grid-cols-2 gap-3 sm:grid-cols-4 lg:grid-cols-6">
              {[
                ['Version', `v${sysStatusQ.data.version}`],
                ['Go Runtime', `${sysStatusQ.data.go_version} (${sysStatusQ.data.os}/${sysStatusQ.data.arch})`],
                ['Heap Alloc', `${sysStatusQ.data.heap_alloc_mb} MB`],
                ['Sys Memory', `${sysStatusQ.data.sys_memory_mb} MB`],
                ['Goroutines', String(sysStatusQ.data.goroutines)],
                ['Connected Agents', String(sysStatusQ.data.connected_agents)],
              ].map(([label, val]) => (
                <div key={label} className="rounded border border-slate-800 bg-slate-950/70 p-2.5">
                  <div className="text-[10px] uppercase text-slate-400">{label}</div>
                  <div className="mt-1 truncate font-mono font-semibold tabular-nums text-slate-200">{val}</div>
                </div>
              ))}
            </div>
            <div className="flex flex-wrap gap-2">
              {Object.entries(sysStatusQ.data.counts || {}).map(([k, v]) => (
                <span key={k} className="rounded border border-slate-800 bg-slate-950/70 px-2.5 py-1 font-mono text-[11px] tabular-nums text-slate-300">
                  {k}: <strong className="text-cyan-300">{v}</strong>
                </span>
              ))}
              <span className="rounded border border-slate-800 bg-slate-950/70 px-2.5 py-1 font-mono text-[11px] tabular-nums text-slate-300">
                uptime: <strong className="text-emerald-300">{formatUptime(sysStatusQ.data.uptime_sec)}</strong> | kek: {sysStatusQ.data.kek_configured ? 'configured' : 'ephemeral'}
              </span>
            </div>
          </div>
        ) : (
          <StatCardsSkeleton count={4} />
        )}
      </div>
      )}
    </div>
  );
}
