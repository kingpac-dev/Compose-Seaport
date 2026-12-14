import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Bell, Shield, UploadCloud, Users } from 'lucide-react';
import { apiFetch } from '../api/client';
import { useI18n } from '../i18n';

interface Props {
  orgId: string;
}

export function SettingsPage({ orgId }: Props) {
  const { t } = useI18n();
  const [newEmail, setNewEmail] = useState('');
  const [newPass, setNewPass] = useState('');
  const [newRole, setNewRole] = useState('developer');

  const [chKind, setChKind] = useState<'slack' | 'discord' | 'telegram' | 'webhook'>('slack');
  const [chName, setChName] = useState('');
  const [chURL, setChURL] = useState('');

  const [upgradeCmd, setUpgradeCmd] = useState('');

  const usersQ = useQuery({
    queryKey: ['users'],
    queryFn: () => apiFetch<{ users: Array<{ id: string; email: string; display_name: string; is_superadmin: boolean }> }>('/api/v1/users'),
  });
  const auditQ = useQuery({
    queryKey: ['audit', orgId],
    queryFn: () => apiFetch<Array<{ id: string; actor_email: string; action: string; resource_type: string; diff_text: string; created_at: number }>>(`/api/v1/audit?org_id=${orgId}`),
    enabled: !!orgId,
  });
  const notifQ = useQuery({
    queryKey: ['notifications', orgId],
    queryFn: () => apiFetch<Array<{ id: string; kind: string; name: string; target_url: string }>>(`/api/v1/notifications?org_id=${orgId}`),
    enabled: !!orgId,
  });
  const swarmQ = useQuery({
    queryKey: ['swarm'],
    queryFn: () => apiFetch<{ enabled: boolean; live_restore_enabled: boolean; conflict_warning?: string }>('/api/v1/swarm/status'),
  });

  async function addUser(e: React.FormEvent) {
    e.preventDefault();
    await apiFetch('/api/v1/users', {
      method: 'POST',
      body: JSON.stringify({ email: newEmail, display_name: newEmail.split('@')[0], password: newPass, org_id: orgId, role: newRole }),
    });
    setNewEmail('');
    setNewPass('');
    void usersQ.refetch();
  }

  async function addNotif(e: React.FormEvent) {
    e.preventDefault();
    await apiFetch('/api/v1/notifications', {
      method: 'POST',
      body: JSON.stringify({ org_id: orgId, kind: chKind, name: chName, target_url: chURL }),
    });
    setChName('');
    setChURL('');
    void notifQ.refetch();
  }

  async function checkUpgrade() {
    const res = await apiFetch<{ command: string; note: string }>('/api/v1/upgrade/check', {
      method: 'POST',
      body: JSON.stringify({ target_tag: 'latest' }),
    });
    setUpgradeCmd(`${res.command}\n# ${res.note}`);
  }

  return (
    <div className="space-y-6">
      <h2 className="text-xl font-bold">{t.settings.title}</h2>

      <div className="grid grid-cols-1 gap-6 lg:grid-cols-2">
        <div className="seaport-card space-y-4 p-5 text-xs">
          <div className="flex items-center gap-2 text-sm font-semibold"><Users className="h-4 w-4 text-cyan-400" /> {t.settings.users}</div>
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
          <div className="space-y-1.5">
            {(usersQ.data?.users || []).map((u) => (
              <div key={u.id} className="flex justify-between rounded border border-slate-800 bg-slate-950/70 px-3 py-2">
                <span>{u.email}</span>
                <span className="text-cyan-300">{u.is_superadmin ? 'superadmin' : 'scoped'}</span>
              </div>
            ))}
          </div>
        </div>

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
              <div key={c.id} className="flex justify-between rounded border border-slate-800 bg-slate-950/70 px-3 py-2 font-mono">
                <span>[{c.kind}] {c.name}</span>
                <span className="truncate text-slate-500 max-w-[200px]">{c.target_url}</span>
              </div>
            ))}
          </div>
        </div>
      </div>

      <div className="grid grid-cols-1 gap-6 lg:grid-cols-2">
        <div className="seaport-card space-y-3 p-5 text-xs">
          <div className="flex items-center gap-2 text-sm font-semibold"><Shield className="h-4 w-4 text-emerald-400" /> {t.settings.audit}</div>
          <div className="max-h-64 space-y-2 overflow-auto">
            {(auditQ.data || []).map((a) => (
              <div key={a.id} className="rounded border border-slate-800 bg-slate-950/70 p-2.5">
                <div className="flex justify-between font-semibold">
                  <span className="text-cyan-300">{a.action}</span>
                  <span className="text-slate-400">{a.actor_email}</span>
                </div>
                {a.diff_text && <pre className="mt-1.5 overflow-auto font-mono text-[11px] text-slate-300">{a.diff_text}</pre>}
              </div>
            ))}
          </div>
        </div>

        <div className="seaport-card space-y-4 p-5 text-xs">
          <div className="flex items-center gap-2 text-sm font-semibold"><UploadCloud className="h-4 w-4 text-cyan-400" /> {t.settings.upgrade} & Swarm</div>
          <div className="rounded border border-slate-800 bg-slate-950/70 p-3">
            Swarm Mode: {swarmQ.data?.enabled ? 'Active' : 'Standalone Compose (Default)'} | live-restore: {String(swarmQ.data?.live_restore_enabled ?? false)}
            {swarmQ.data?.conflict_warning && <div className="mt-1 text-rose-400">{swarmQ.data.conflict_warning}</div>}
          </div>
          <button type="button" onClick={checkUpgrade} className="seaport-btn-secondary">Prepare Zero-Interrupt Self-Upgrade</button>
          {upgradeCmd && <pre className="overflow-auto rounded border border-slate-800 bg-slate-950 p-3 font-mono text-emerald-300">{upgradeCmd}</pre>}
        </div>
      </div>
    </div>
  );
}
