import { useState } from 'react';
import { Anchor } from 'lucide-react';
import { apiFetch, type SetupStatus } from '../api/client';
import { useI18n } from '../i18n';

interface Props {
  status: SetupStatus;
  onSuccess: () => void;
}

export function LoginPage({ status, onSuccess }: Props) {
  const { t, locale, setLocale } = useI18n();
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);

  async function handleLogin(e: React.FormEvent) {
    e.preventDefault();
    setError('');
    setBusy(true);
    try {
      const res = await apiFetch<{ token: string }>('/api/v1/auth/login', {
        method: 'POST',
        body: JSON.stringify({ email, password }),
      });
      localStorage.setItem('seaport_token', res.token);
      onSuccess();
    } catch (err) {
      setError((err as Error).message);
    } finally {
      setBusy(false);
    }
  }

  async function handleOIDC() {
    try {
      localStorage.removeItem('seaport_token');
      const res = await apiFetch<{ redirect_url: string }>('/api/v1/auth/oidc/login');
      window.location.href = res.redirect_url;
    } catch (err) {
      setError((err as Error).message);
    }
  }

  return (
    <div className="flex min-h-screen items-center justify-center bg-slate-950 p-6">
      <div className="seaport-card w-full max-w-md p-8">
        <div className="mb-6 flex items-center justify-between">
          <div className="flex items-center gap-3">
            <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-cyan-500/15 text-cyan-400">
              <Anchor className="h-5 w-5" />
            </div>
            <div>
              <h1 className="text-lg font-bold">{t.login.title}</h1>
              <p className="text-xs text-slate-400">{t.tagline}</p>
            </div>
          </div>
          <button type="button" onClick={() => setLocale(locale === 'en' ? 'th' : 'en')} className="seaport-btn-secondary text-xs">
            {locale === 'en' ? 'TH' : 'EN'}
          </button>
        </div>

        {error && <div className="mb-4 rounded-lg border border-rose-500/40 bg-rose-500/10 p-3 text-sm text-rose-300">{error}</div>}

        <form onSubmit={handleLogin} className="space-y-4">
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-300">Email</label>
            <input className="seaport-input" type="email" required value={email} onChange={(e) => setEmail(e.target.value)} />
          </div>
          <div>
            <label className="mb-1 block text-xs font-medium text-slate-300">Password</label>
            <input className="seaport-input" type="password" required value={password} onChange={(e) => setPassword(e.target.value)} />
          </div>
          <button type="submit" disabled={busy} className="seaport-btn-primary w-full py-2.5">
            {busy ? '...' : t.login.submit}
          </button>
        </form>

        {status?.oidc_enabled && (
          <button type="button" onClick={handleOIDC} className="seaport-btn-secondary mt-3 w-full">
            {t.login.oidc} ({status.oidc_provider || 'OIDC'})
          </button>
        )}
      </div>
    </div>
  );
}
