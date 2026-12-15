import { useState } from 'react';
import { Anchor, HardDrive, Network, Rocket, ShieldCheck } from 'lucide-react';
import { apiFetch, type SetupStatus } from '../api/client';
import { useI18n } from '../i18n';

interface Props {
  status: SetupStatus;
  onSuccess: () => void;
}

export function LoginPage({ status, onSuccess }: Props) {
  const { t, locale, setLocale } = useI18n();
  const isTH = locale === 'th';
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
    <div className="seaport-canvas relative flex min-h-screen items-center justify-center p-6">
      <div className="mx-auto grid w-full max-w-5xl grid-cols-1 items-center gap-8 lg:grid-cols-12">
        {/* Left: Systems Architecture Brand Showcase */}
        <div className="hidden space-y-6 lg:col-span-7 lg:block">
          <div className="inline-flex items-center gap-2 rounded-full border border-cyan-500/30 bg-cyan-500/10 px-3 py-1 text-xs font-medium text-cyan-300">
            <span className="seaport-pulse-dot" /> Compose Seaport v2.0 • Hybrid Control Plane
          </div>
          <div className="space-y-2">
            <h1 className="text-3xl font-bold tracking-tight text-slate-50">
              {isTH ? 'ควบคุมโครงสร้างพื้นฐานแบบ File-First ไร้ข้อจำกัดล็อกอินระบบปิด' : 'File-First Infrastructure Control Without Lock-In'}
            </h1>
            <p className="max-w-xl text-sm leading-relaxed text-slate-400">
              {isTH
                ? 'ไบนารี Go เดี่ยวที่ผสาน Docker Engine v29, K3s/Kubernetes และ Outbound mTLS Agent บริหารจากไฟล์จริงบนโฮสต์อย่างปลอดภัย'
                : 'Single Go static binary managing Docker Engine v29, K3s/Kubernetes, and outbound mTLS worker fleets directly from kernel-confined host files.'}
            </p>
          </div>
          <div className="grid grid-cols-2 gap-3 text-xs">
            <div className="seaport-card p-3.5">
              <div className="flex items-center gap-2 font-semibold text-cyan-300">
                <Network className="h-4 w-4" /> Outbound mTLS + yamux
              </div>
              <p className="mt-1 text-[11px] text-slate-400">
                {isTH ? 'เชื่อมต่อโหนดผ่าน :8443 แบบ Outbound ด้วย Ed25519 CA โดยไม่ต้องเปิดพอร์ตขาเข้า' : 'NAT-safe worker tunnels on :8443 using Ed25519 CA — zero inbound agent ports.'}
              </p>
            </div>
            <div className="seaport-card p-3.5">
              <div className="flex items-center gap-2 font-semibold text-emerald-300">
                <HardDrive className="h-4 w-4" /> File-First /opt/stacks
              </div>
              <p className="mt-1 text-[11px] text-slate-400">
                {isTH ? 'กักบริเวณไฟล์ด้วย os.OpenRoot พร้อมตรวจ SHA-256 Disk Drift อัตโนมัติ' : 'os.OpenRoot confined YAML storage with SHA-256 disk drift reconciliation.'}
              </p>
            </div>
            <div className="seaport-card p-3.5">
              <div className="flex items-center gap-2 font-semibold text-sky-300">
                <Rocket className="h-4 w-4" /> 4-Step Rolling Update
              </div>
              <p className="mt-1 text-[11px] text-slate-400">
                {isTH ? 'ตรวจ Readiness Probe ก่อนสลับทราฟฟิก Caddy/Traefik และ Auto-Rollback ทันที' : 'Readiness probe gate, atomic Caddy/Traefik cutover & instant auto-rollback.'}
              </p>
            </div>
            <div className="seaport-card p-3.5">
              <div className="flex items-center gap-2 font-semibold text-amber-300">
                <ShieldCheck className="h-4 w-4" /> Envelope AES-256-GCM
              </div>
              <p className="mt-1 text-[11px] text-slate-400">
                {isTH ? 'แยก DEK ต่อองค์กร, Casbin RBAC และป้องกัน Brute-Force ด้วย Rate Limit' : 'Per-tenant rotatable DEKs, Casbin domain RBAC & rate-limited auth.'}
              </p>
            </div>
          </div>
        </div>

        {/* Right: Elevated Sign-In Form */}
        <div className="seaport-card w-full p-8 lg:col-span-5">
          <div className="mb-6 flex items-center justify-between">
            <div className="flex items-center gap-3">
              <div className="flex h-10 w-10 items-center justify-center rounded-xl border border-cyan-500/30 bg-cyan-500/15 text-cyan-400">
                <Anchor className="h-5 w-5" />
              </div>
              <div>
                <h2 className="text-lg font-bold text-slate-100">{t.login.title}</h2>
                <p className="text-xs text-slate-400">{t.tagline}</p>
              </div>
            </div>
            <button type="button" onClick={() => setLocale(locale === 'en' ? 'th' : 'en')} className="seaport-btn-secondary py-1.5 text-xs">
              {locale === 'en' ? 'TH' : 'EN'}
            </button>
          </div>

          {error && <div className="mb-4 rounded-xl border border-rose-500/40 bg-rose-500/10 p-3 text-xs text-rose-300">{error}</div>}

          <form onSubmit={handleLogin} className="space-y-4">
            <div>
              <label htmlFor="login-email" className="mb-1.5 block text-xs font-medium text-slate-300">
                {isTH ? 'อีเมล' : 'Email'}
              </label>
              <input id="login-email" className="seaport-input" type="email" required autoFocus value={email} onChange={(e) => setEmail(e.target.value)} />
            </div>
            <div>
              <label htmlFor="login-password" className="mb-1.5 block text-xs font-medium text-slate-300">
                {isTH ? 'รหัสผ่าน' : 'Password'}
              </label>
              <input id="login-password" className="seaport-input" type="password" required value={password} onChange={(e) => setPassword(e.target.value)} />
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

          <div className="mt-5 flex items-center justify-between border-t border-slate-800/80 pt-4 font-mono text-[10px] text-slate-400">
            <span>DB: {status.db_driver}</span>
            <span>{status.kek_configured ? 'KEK: Active' : 'KEK: Ephemeral'}</span>
          </div>
        </div>
      </div>
    </div>
  );
}
