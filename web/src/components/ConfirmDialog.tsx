import React, { createContext, useCallback, useContext, useEffect, useRef, useState } from 'react';
import { AlertTriangle, ShieldAlert, X } from 'lucide-react';
import { useI18n } from '../i18n';

export interface ConfirmOptions {
  title: string;
  description: string;
  targetBadge?: string;
  blastRadius?: string;
  confirmLabel?: string;
  cancelLabel?: string;
  tone?: 'danger' | 'warning' | 'info';
  requireText?: string;
}

type ConfirmFn = (opts: ConfirmOptions) => Promise<boolean>;

const ConfirmContext = createContext<ConfirmFn | null>(null);

export function ConfirmProvider({ children }: { children: React.ReactNode }) {
  const { locale } = useI18n();
  const isTH = locale === 'th';
  const [req, setReq] = useState<ConfirmOptions | null>(null);
  const [typed, setTyped] = useState('');
  const resolverRef = useRef<((ok: boolean) => void) | null>(null);
  const cancelBtnRef = useRef<HTMLButtonElement | null>(null);

  const settle = useCallback((ok: boolean) => {
    const resolve = resolverRef.current;
    resolverRef.current = null;
    setReq(null);
    setTyped('');
    resolve?.(ok);
  }, []);

  const confirm = useCallback<ConfirmFn>((opts) => {
    if (resolverRef.current) {
      resolverRef.current(false);
    }
    setTyped('');
    setReq(opts);
    return new Promise<boolean>((resolve) => {
      resolverRef.current = resolve;
    });
  }, []);

  useEffect(() => {
    if (!req) return;
    const raf = window.requestAnimationFrame(() => {
      if (req.tone === 'danger' && !req.requireText) {
        cancelBtnRef.current?.focus();
      }
    });
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        settle(false);
      }
    };
    window.addEventListener('keydown', onKey);
    return () => {
      window.cancelAnimationFrame(raf);
      window.removeEventListener('keydown', onKey);
    };
  }, [req, settle]);

  const tone = req?.tone ?? 'danger';
  const needText = req?.requireText?.trim() || '';
  const confirmDisabled = needText ? typed.trim() !== needText : false;

  return (
    <ConfirmContext.Provider value={confirm}>
      {children}
      {req && (
        <div
          className="fixed inset-0 z-[80] flex items-center justify-center bg-slate-950/80 p-4 backdrop-blur-sm"
          role="alertdialog"
          aria-modal="true"
          aria-labelledby="seaport-confirm-title"
          aria-describedby="seaport-confirm-desc"
          onClick={(e) => {
            if (e.target === e.currentTarget) settle(false);
          }}
        >
          <div className="seaport-card w-full max-w-md space-y-4 border-slate-700/90 p-5 shadow-2xl">
            <div className="flex items-start justify-between gap-3">
              <div className="flex items-start gap-3">
                <div
                  className={`flex h-9 w-9 shrink-0 items-center justify-center rounded-xl border ${
                    tone === 'danger'
                      ? 'border-rose-500/40 bg-rose-500/15 text-rose-300'
                      : tone === 'warning'
                      ? 'border-amber-500/40 bg-amber-500/15 text-amber-300'
                      : 'border-cyan-500/40 bg-cyan-500/15 text-cyan-300'
                  }`}
                >
                  {tone === 'danger' ? <ShieldAlert className="h-5 w-5" /> : <AlertTriangle className="h-5 w-5" />}
                </div>
                <div className="space-y-1">
                  <h3 id="seaport-confirm-title" className="text-sm font-bold text-slate-100">
                    {req.title}
                  </h3>
                  {req.targetBadge && (
                    <span className="inline-block rounded-md border border-slate-700 bg-slate-950 px-2 py-0.5 font-mono text-[11px] text-cyan-300">
                      {req.targetBadge}
                    </span>
                  )}
                </div>
              </div>
              <button
                type="button"
                onClick={() => settle(false)}
                className="rounded-lg p-1 text-slate-400 hover:bg-slate-800 hover:text-slate-100"
                aria-label="Close confirmation"
              >
                <X className="h-4 w-4" />
              </button>
            </div>

            <p id="seaport-confirm-desc" className="text-xs leading-relaxed text-slate-300">
              {req.description}
            </p>

            {req.blastRadius && (
              <div
                className={`rounded-xl border px-3 py-2 text-[11px] ${
                  tone === 'danger'
                    ? 'border-rose-500/30 bg-rose-500/10 text-rose-200'
                    : 'border-amber-500/30 bg-amber-500/10 text-amber-200'
                }`}
              >
                {req.blastRadius}
              </div>
            )}

            {needText && (
              <label className="block space-y-1.5 text-xs">
                <span className="text-slate-300">
                  {isTH ? 'พิมพ์' : 'Type'}{' '}
                  <code className="rounded bg-slate-800 px-1.5 py-0.5 font-mono text-rose-300">{needText}</code>{' '}
                  {isTH ? 'เพื่อยืนยัน' : 'to confirm'}
                </span>
                <input
                  autoFocus
                  className="seaport-input font-mono text-xs"
                  placeholder={needText}
                  value={typed}
                  onChange={(e) => setTyped(e.target.value)}
                />
              </label>
            )}

            <div className="flex justify-end gap-2 pt-1">
              <button ref={cancelBtnRef} type="button" onClick={() => settle(false)} className="seaport-btn-secondary text-xs">
                {req.cancelLabel || (isTH ? 'ยกเลิก' : 'Cancel')}
              </button>
              <button
                type="button"
                disabled={confirmDisabled}
                onClick={() => settle(true)}
                className={
                  tone === 'danger'
                    ? 'seaport-btn-danger text-xs'
                    : tone === 'warning'
                    ? 'inline-flex items-center justify-center gap-2 rounded-xl border border-amber-500/50 bg-amber-500/20 px-4 py-2 text-xs font-semibold text-amber-200 transition hover:bg-amber-500/30 disabled:opacity-50'
                    : 'seaport-btn-primary text-xs'
                }
              >
                {req.confirmLabel || (isTH ? 'ยืนยันดำเนินการ' : 'Confirm')}
              </button>
            </div>
          </div>
        </div>
      )}
    </ConfirmContext.Provider>
  );
}

export function useConfirm(): ConfirmFn {
  const ctx = useContext(ConfirmContext);
  if (!ctx) {
    throw new Error('useConfirm must be used within ConfirmProvider');
  }
  return ctx;
}
