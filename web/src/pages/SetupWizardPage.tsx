import { useState } from 'react';
import { Anchor, ShieldAlert, ShieldCheck } from 'lucide-react';
import { apiFetch, type SetupStatus } from '../api/client';
import { useI18n } from '../i18n';

interface Props {
  status: SetupStatus;
  onComplete: () => void;
}

export function SetupWizardPage({ status, onComplete }: Props) {
  const { t, locale, setLocale } = useI18n();
  const [email, setEmail] = useState('admin@seaport.local');
  const [displayName, setDisplayName] = useState('Platform Admin');
  const [password, setPassword] = useState('');
  const [orgName, setOrgName] = useState('Default Organization');
  const [projectName, setProjectName] = useState('Core Platform');
  const [envName, setEnvName] = useState('production');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    setError('');
    setBusy(true);
    try {
      const res = await apiFetch<{ token: string }>('/api/v1/setup/complete', {
        method: 'POST',
        body: JSON.stringify({
          email,
          display_name: displayName,
          password,
          org_name: orgName,
          project_name: projectName,
          env_name: envName,
        }),
      });
      localStorage.setItem('seaport_token', res.token);
      onComplete();
    } catch (err) {
      setError((err as Error).message);
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="flex min-h-screen items-center justify-center bg-slate-950 p-6">
      <div className="seaport-card w-full max-w-xl p-8">
        <div className="mb-6 flex items-center justify-between">
          <div className="flex items-center gap-3">
            <div className="flex h-11 w-11 items-center justify-center rounded-xl bg-cyan-500/15 text-cyan-400">
              <Anchor className="h-6 w-6" />
            </div>
            <div>
              <h1 className="text-xl font-bold text-slate-100">{t.setup.title}</h1>
              <p className="text-xs text-slate-400">{t.setup.subtitle}</p>
            </div>
          </div>
          <button
            type="button"
            onClick={() => setLocale(locale === 'en' ? 'th' : 'en')}
            className="seaport-btn-secondary text-xs"
          >
            {locale === 'en' ? 'TH' : 'EN'}
          </button>
        </div>

        <div
          className={`mb-5 flex items-start gap-2.5 rounded-lg border p-3 text-xs ${
            status.kek_configured
              ? 'border-emerald-500/30 bg-emerald-500/10 text-emerald-300'
              : 'border-amber-500/30 bg-amber-500/10 text-amber-300'
          }`}
        >
          {status.kek_configured ? <ShieldCheck className="mt-0.5 h-4 w-4 shrink-0" /> : <ShieldAlert className="mt-0.5 h-4 w-4 shrink-0" />}
          <div>
            <div>{status.kek_configured ? t.setup.kekOk : t.setup.kekWarn}</div>
            <div className="mt-1 text-slate-400">
              DB: <span className="font-mono">{status.db_driver}</span> | Stacks: <span className="font-mono">{status.default_stacks_dir}</span>
            </div>
          </div>
        </div>

        {error && <div className="mb-4 rounded-lg border border-rose-500/40 bg-rose-500/10 p-3 text-sm text-rose-300">{error}</div>}

        <form onSubmit={handleSubmit} className="space-y-4">
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-300">{t.setup.email}</label>
              <input className="seaport-input" type="email" required value={email} onChange={(e) => setEmail(e.target.value)} />
            </div>
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-300">{t.setup.displayName}</label>
              <input className="seaport-input" required value={displayName} onChange={(e) => setDisplayName(e.target.value)} />
            </div>
          </div>
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-300">{t.setup.password}</label>
            <input className="seaport-input" type="password" minLength={8} required value={password} onChange={(e) => setPassword(e.target.value)} />
          </div>
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-300">{t.setup.orgName}</label>
              <input className="seaport-input" required value={orgName} onChange={(e) => setOrgName(e.target.value)} />
            </div>
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-300">{t.setup.projectName}</label>
              <input className="seaport-input" required value={projectName} onChange={(e) => setProjectName(e.target.value)} />
            </div>
            <div>
              <label className="mb-1 block text-xs font-medium text-slate-300">{t.setup.envName}</label>
              <input className="seaport-input" required value={envName} onChange={(e) => setEnvName(e.target.value)} />
            </div>
          </div>
          <button type="submit" disabled={busy} className="seaport-btn-primary w-full py-2.5">
            {busy ? '...' : t.setup.submit}
          </button>
        </form>
      </div>
    </div>
  );
}
