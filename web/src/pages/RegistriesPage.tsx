import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { CheckCircle2, Edit3, PackageCheck, Plus, ShieldCheck, Trash2, X } from 'lucide-react';
import { apiFetch, type RegistryItem } from '../api/client';
import { useI18n } from '../i18n';

interface Props {
  orgId: string;
}

const PROVIDER_DEFAULTS: Record<string, string> = {
  dockerhub: 'https://index.docker.io/v1/',
  ghcr: 'https://ghcr.io',
  harbor: 'https://harbor.example.com',
  gitlab: 'https://registry.gitlab.com',
  ecr: 'https://123456789012.dkr.ecr.ap-southeast-1.amazonaws.com',
  custom: 'https://registry.example.com',
};

export function RegistriesPage({ orgId }: Props) {
  const { t } = useI18n();
  const [statusMsg, setStatusMsg] = useState('');
  const [errorMsg, setErrorMsg] = useState('');

  const [name, setName] = useState('');
  const [provider, setProvider] = useState('dockerhub');
  const [url, setUrl] = useState(PROVIDER_DEFAULTS.dockerhub);
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [tlsSkip, setTlsSkip] = useState(false);

  const [editing, setEditing] = useState<RegistryItem | null>(null);
  const [editName, setEditName] = useState('');
  const [editURL, setEditURL] = useState('');
  const [editUser, setEditUser] = useState('');
  const [editPass, setEditPass] = useState('');
  const [editSkip, setEditSkip] = useState(false);
  const [testingId, setTestingId] = useState('');

  const regQ = useQuery({
    queryKey: ['registries', orgId],
    queryFn: () => apiFetch<RegistryItem[]>(`/api/v1/registries?org_id=${encodeURIComponent(orgId)}`),
    enabled: !!orgId,
  });

  function selectProvider(p: string) {
    setProvider(p);
    if (!url || Object.values(PROVIDER_DEFAULTS).includes(url)) {
      setUrl(PROVIDER_DEFAULTS[p] || '');
    }
  }

  async function createRegistry(e: React.FormEvent) {
    e.preventDefault();
    setErrorMsg('');
    setStatusMsg('');
    try {
      await apiFetch<RegistryItem>('/api/v1/registries', {
        method: 'POST',
        body: JSON.stringify({
          org_id: orgId,
          name: name.trim(),
          provider,
          url: url.trim(),
          username: username.trim(),
          password,
          tls_skip_verify: tlsSkip,
        }),
      });
      setName('');
      setUsername('');
      setPassword('');
      setTlsSkip(false);
      setStatusMsg('Registry saved with AES-256-GCM Vault protection.');
      void regQ.refetch();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : 'Failed to create registry');
    }
  }

  function openEdit(r: RegistryItem) {
    setEditing(r);
    setEditName(r.name);
    setEditURL(r.url);
    setEditUser(r.username);
    setEditPass('');
    setEditSkip(r.tls_skip_verify);
  }

  async function saveEdit(e: React.FormEvent) {
    e.preventDefault();
    if (!editing) return;
    setErrorMsg('');
    setStatusMsg('');
    try {
      await apiFetch<RegistryItem>(`/api/v1/registries/${encodeURIComponent(editing.id)}`, {
        method: 'PUT',
        body: JSON.stringify({
          name: editName.trim(),
          url: editURL.trim(),
          username: editUser.trim(),
          ...(editPass ? { password: editPass } : {}),
          tls_skip_verify: editSkip,
        }),
      });
      setEditing(null);
      setStatusMsg(`Updated registry "${editName.trim()}".`);
      void regQ.refetch();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : 'Failed to update registry');
    }
  }

  async function deleteRegistry(r: RegistryItem) {
    if (!window.confirm(`Delete registry "${r.name}"?`)) return;
    setErrorMsg('');
    setStatusMsg('');
    try {
      await apiFetch(`/api/v1/registries/${encodeURIComponent(r.id)}`, { method: 'DELETE' });
      setStatusMsg(`Deleted registry "${r.name}".`);
      void regQ.refetch();
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : 'Failed to delete registry');
    }
  }

  async function testRegistry(r: RegistryItem) {
    setTestingId(r.id);
    setErrorMsg('');
    setStatusMsg('');
    try {
      const res = await apiFetch<{ reachable: boolean; auth_ok: boolean; status_code: number; message: string }>(
        `/api/v1/registries/${encodeURIComponent(r.id)}/test`,
        { method: 'POST' }
      );
      if (res.reachable && res.auth_ok) {
        setStatusMsg(`${r.name}: ${res.message}`);
      } else {
        setErrorMsg(`${r.name}: ${res.message} (HTTP ${res.status_code})`);
      }
    } catch (err) {
      setErrorMsg(err instanceof Error ? err.message : 'Connection test failed');
    } finally {
      setTestingId('');
    }
  }

  return (
    <div className="space-y-6">
      <div>
        <h2 className="text-xl font-bold">{t.registries.title}</h2>
        <p className="text-xs text-slate-400">{t.registries.subtitle}</p>
      </div>

      {errorMsg && <div className="rounded-lg border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-xs text-rose-200">{errorMsg}</div>}
      {statusMsg && <div className="rounded-lg border border-cyan-500/30 bg-cyan-500/10 px-3 py-2 text-xs text-cyan-200">{statusMsg}</div>}

      <form onSubmit={createRegistry} className="seaport-card space-y-3 p-5 text-xs">
        <div className="flex items-center gap-2 text-sm font-semibold">
          <Plus className="h-4 w-4 text-cyan-400" /> {t.registries.addBtn}
        </div>
        <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-5">
          <input
            className="seaport-input"
            placeholder="Name (e.g. KingPac Harbor)"
            required
            value={name}
            onChange={(e) => setName(e.target.value)}
          />
          <select className="seaport-input" value={provider} onChange={(e) => selectProvider(e.target.value)}>
            <option value="dockerhub">Docker Hub</option>
            <option value="ghcr">GitHub Container Registry (GHCR)</option>
            <option value="harbor">Harbor</option>
            <option value="gitlab">GitLab Registry</option>
            <option value="ecr">AWS ECR</option>
            <option value="custom">Custom OCI v2</option>
          </select>
          <input
            className="seaport-input font-mono"
            placeholder="https://ghcr.io"
            required
            value={url}
            onChange={(e) => setUrl(e.target.value)}
          />
          <input
            className="seaport-input"
            placeholder="Username"
            value={username}
            onChange={(e) => setUsername(e.target.value)}
          />
          <input
            className="seaport-input"
            type="password"
            placeholder="Password / PAT"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
          />
        </div>
        <div className="flex flex-wrap items-center justify-between gap-2">
          <label className="flex items-center gap-2 text-slate-300">
            <input type="checkbox" checked={tlsSkip} onChange={(e) => setTlsSkip(e.target.checked)} />
            Skip TLS certificate verification (internal/self-signed registry)
          </label>
          <button type="submit" disabled={!orgId} className="seaport-btn-primary disabled:opacity-50">
            <Plus className="h-3.5 w-3.5" /> {t.registries.addBtn}
          </button>
        </div>
      </form>

      <div className="seaport-card overflow-x-auto p-4 text-xs">
        <table className="w-full text-left">
          <thead className="border-b border-slate-800 text-slate-400">
            <tr>
              <th className="py-2">Name</th>
              <th>Provider</th>
              <th>Registry URL</th>
              <th>Username</th>
              <th>Credentials</th>
              <th className="text-right">Actions</th>
            </tr>
          </thead>
          <tbody>
            {(regQ.data || []).map((r) => (
              <tr key={r.id} className="border-b border-slate-900">
                <td className="py-2.5 font-semibold text-slate-100">{r.name}</td>
                <td>
                  <span className="rounded bg-slate-800 px-2 py-0.5 text-[10px] uppercase text-cyan-300">{r.provider}</span>
                </td>
                <td className="font-mono text-slate-300">{r.url}</td>
                <td className="text-slate-300">{r.username || '-'}</td>
                <td>
                  {r.has_secret ? (
                    <span className="inline-flex items-center gap-1 rounded bg-emerald-500/15 px-2 py-0.5 text-[10px] text-emerald-300">
                      <ShieldCheck className="h-3 w-3" /> Sealed in Vault
                    </span>
                  ) : (
                    <span className="text-slate-500">Anonymous</span>
                  )}
                </td>
                <td className="flex justify-end gap-2 py-2">
                  <button
                    type="button"
                    disabled={testingId === r.id}
                    onClick={() => testRegistry(r)}
                    className="seaport-btn-secondary px-2.5 py-1 text-[11px]"
                  >
                    <PackageCheck className="h-3.5 w-3.5 text-cyan-400" />
                    {testingId === r.id ? 'Testing...' : 'Test Auth'}
                  </button>
                  <button type="button" onClick={() => openEdit(r)} className="seaport-btn-secondary px-2 py-1" title="Edit">
                    <Edit3 className="h-3.5 w-3.5" />
                  </button>
                  <button
                    type="button"
                    onClick={() => deleteRegistry(r)}
                    className="seaport-btn-secondary px-2 py-1 text-rose-300"
                    title="Delete"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </td>
              </tr>
            ))}
            {(regQ.data || []).length === 0 && (
              <tr>
                <td colSpan={6} className="py-6 text-center text-slate-500">
                  No private registries configured yet. Docker Hub, GHCR, Harbor, and GitLab images will authenticate automatically once added here.
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>

      {editing && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-950/80 p-4">
          <form onSubmit={saveEdit} className="seaport-card w-full max-w-md space-y-4 p-6 text-xs">
            <div className="flex items-center justify-between">
              <h3 className="flex items-center gap-2 text-sm font-bold text-slate-100">
                <CheckCircle2 className="h-4 w-4 text-cyan-400" /> Edit Registry: {editing.name}
              </h3>
              <button type="button" onClick={() => setEditing(null)} className="text-slate-400 hover:text-slate-200">
                <X className="h-4 w-4" />
              </button>
            </div>
            <label className="block space-y-1">
              <span className="text-slate-300">Name</span>
              <input className="seaport-input" required value={editName} onChange={(e) => setEditName(e.target.value)} />
            </label>
            <label className="block space-y-1">
              <span className="text-slate-300">URL</span>
              <input className="seaport-input font-mono" required value={editURL} onChange={(e) => setEditURL(e.target.value)} />
            </label>
            <label className="block space-y-1">
              <span className="text-slate-300">Username</span>
              <input className="seaport-input" value={editUser} onChange={(e) => setEditUser(e.target.value)} />
            </label>
            <label className="block space-y-1">
              <span className="text-slate-300">New Password / PAT (leave empty to keep existing)</span>
              <input className="seaport-input" type="password" value={editPass} onChange={(e) => setEditPass(e.target.value)} />
            </label>
            <label className="flex items-center gap-2 text-slate-300">
              <input type="checkbox" checked={editSkip} onChange={(e) => setEditSkip(e.target.checked)} />
              Skip TLS certificate verification
            </label>
            <div className="flex justify-end gap-2">
              <button type="button" onClick={() => setEditing(null)} className="seaport-btn-secondary">Cancel</button>
              <button type="submit" className="seaport-btn-primary">Save Changes</button>
            </div>
          </form>
        </div>
      )}
    </div>
  );
}
