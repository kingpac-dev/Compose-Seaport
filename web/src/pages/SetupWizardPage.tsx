import { useState } from 'react';
import { Anchor, HardDrive, Network, Rocket, ShieldAlert, ShieldCheck } from 'lucide-react';
import { apiFetch, type SetupStatus } from '../api/client';
import { useI18n } from '../i18n';

interface Props {
  status: SetupStatus;
  onComplete: () => void;
}

export function SetupWizardPage({ status, onComplete }: Props) {
  const { t, locale, setLocale } = useI18n();
  const isTH = locale === 'th';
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
    <div className="seaport-canvas relative flex min-h-screen items-center justify-center p-6">
      <div className="mx-auto grid w-full max-w-6xl grid-cols-1 items-center gap-8 lg:grid-cols-12">
        {/* Left: Architecture Guarantees */}
        <div className="hidden space-y-6 lg:col-span-5 lg:block">
          <div className="inline-flex items-center gap-2 rounded-full border border-cyan-500/30 bg-cyan-500/10 px-3 py-1 text-xs font-medium text-cyan-300">
            <span className="seaport-pulse-dot" />
            {isTH ? 'ติดตั้ง Control Plane ครั้งแรก • v2.0' : 'First-Run Control Plane Bootstrap • v2.0'}
          </div>
          <div className="space-y-2">
            <h1 className="text-3xl font-bold tracking-tight text-slate-50">
              {isTH ? 'ระบบบริหาร Compose และ K3s มาตรฐาน Production' : 'Production-Hardened Compose & K3s Orchestration'}
            </h1>
            <p className="text-sm leading-relaxed text-slate-400">
              {isTH
                ? 'เริ่มต้นสร้างองค์กร โปรเจกต์ และสภาพแวดล้อม Production แรกของคุณในขั้นตอนเดียว'
                : 'Initialize your first Organization, Project, and Production Environment cleanly in one atomic step.'}
            </p>
          </div>
          <div className="space-y-3 text-xs">
            <div className="seaport-card flex items-start gap-3 p-3.5">
              <HardDrive className="mt-0.5 h-4 w-4 shrink-0 text-emerald-400" />
              <div>
                <div className="font-semibold text-slate-100">os.OpenRoot File-First Storage</div>
                <div className="text-[11px] text-slate-400">
                  {isTH ? 'แก้ไขผ่าน Web IDE หรือ CLI บนโฮสต์ได้อิสระโดยไม่ผูกติดฐานข้อมูล' : 'Keep editing via Web IDE or host CLI without database lock-in.'}
                </div>
              </div>
            </div>
            <div className="seaport-card flex items-start gap-3 p-3.5">
              <Network className="mt-0.5 h-4 w-4 shrink-0 text-sky-400" />
              <div>
                <div className="font-semibold text-slate-100">Outbound Ed25519 mTLS + yamux Hub</div>
                <div className="text-[11px] text-slate-400">
                  {isTH ? 'ขยายโหนดหลัง NAT/Firewall ได้ปลอดภัยโดยไม่ต้องเปิดพอร์ตขาเข้า' : 'Scale horizontally behind NAT/firewalls with zero exposed agent ports.'}
                </div>
              </div>
            </div>
            <div className="seaport-card flex items-start gap-3 p-3.5">
              <Rocket className="mt-0.5 h-4 w-4 shrink-0 text-cyan-400" />
              <div>
                <div className="font-semibold text-slate-100">Built-In Portainer.io Co-Existence &amp; Bridge</div>
                <div className="text-[11px] text-slate-400">
                  {isTH ? 'ซิงค์ Portainer endpoints และรับช่วงต่อ Stack โดยไม่หยุดคอนเทนเนอร์เดิม' : 'Sync Portainer endpoints and adopt running stacks with zero container downtime.'}
                </div>
              </div>
            </div>
          </div>
        </div>

        {/* Right: Setup Form */}
        <div className="seaport-card w-full p-8 lg:col-span-7">
          <div className="mb-6 flex items-center justify-between">
            <div className="flex items-center gap-3">
              <div className="flex h-11 w-11 items-center justify-center rounded-xl border border-cyan-500/30 bg-cyan-500/15 text-cyan-400">
                <Anchor className="h-6 w-6" />
              </div>
              <div>
                <h2 className="text-xl font-bold text-slate-100">{t.setup.title}</h2>
                <p className="text-xs text-slate-400">{t.setup.subtitle}</p>
              </div>
            </div>
            <button
              type="button"
              onClick={() => setLocale(locale === 'en' ? 'th' : 'en')}
              className="seaport-btn-secondary py-1.5 text-xs"
            >
              {locale === 'en' ? 'TH' : 'EN'}
            </button>
          </div>

          <div
            className={`mb-5 flex items-start gap-2.5 rounded-xl border p-3.5 text-xs ${
              status.kek_configured
                ? 'border-emerald-500/30 bg-emerald-500/10 text-emerald-300'
                : 'border-amber-500/30 bg-amber-500/10 text-amber-300'
            }`}
          >
            {status.kek_configured ? <ShieldCheck className="mt-0.5 h-4 w-4 shrink-0" /> : <ShieldAlert className="mt-0.5 h-4 w-4 shrink-0" />}
            <div>
              <div>{status.kek_configured ? t.setup.kekOk : t.setup.kekWarn}</div>
              <div className="mt-1 text-slate-300">
                DB: <span className="font-mono">{status.db_driver}</span> | Stacks: <span className="font-mono">{status.default_stacks_dir}</span>
              </div>
            </div>
          </div>

          {error && <div className="mb-4 rounded-xl border border-rose-500/40 bg-rose-500/10 p-3 text-sm text-rose-300">{error}</div>}

          <form onSubmit={handleSubmit} className="space-y-4">
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
              <div>
                <label htmlFor="setup-email" className="mb-1.5 block text-xs font-medium text-slate-300">{t.setup.email}</label>
                <input id="setup-email" className="seaport-input" type="email" required value={email} onChange={(e) => setEmail(e.target.value)} />
              </div>
              <div>
                <label htmlFor="setup-display-name" className="mb-1.5 block text-xs font-medium text-slate-300">{t.setup.displayName}</label>
                <input id="setup-display-name" className="seaport-input" required value={displayName} onChange={(e) => setDisplayName(e.target.value)} />
              </div>
            </div>
            <div>
              <label htmlFor="setup-password" className="mb-1.5 block text-xs font-medium text-slate-300">{t.setup.password}</label>
              <input id="setup-password" className="seaport-input" type="password" minLength={8} required value={password} onChange={(e) => setPassword(e.target.value)} />
            </div>
            <div className="grid grid-cols-1 gap-4 sm:grid-cols-3">
              <div>
                <label htmlFor="setup-org" className="mb-1.5 block text-xs font-medium text-slate-300">{t.setup.orgName}</label>
                <input id="setup-org" className="seaport-input" required value={orgName} onChange={(e) => setOrgName(e.target.value)} />
              </div>
              <div>
                <label htmlFor="setup-project" className="mb-1.5 block text-xs font-medium text-slate-300">{t.setup.projectName}</label>
                <input id="setup-project" className="seaport-input" required value={projectName} onChange={(e) => setProjectName(e.target.value)} />
              </div>
              <div>
                <label htmlFor="setup-env" className="mb-1.5 block text-xs font-medium text-slate-300">{t.setup.envName}</label>
                <input id="setup-env" className="seaport-input" required value={envName} onChange={(e) => setEnvName(e.target.value)} />
              </div>
            </div>
            <button type="submit" disabled={busy} className="seaport-btn-primary w-full py-2.5">
              {busy ? '...' : t.setup.submit}
            </button>
          </form>
        </div>
      </div>
    </div>
  );
}
