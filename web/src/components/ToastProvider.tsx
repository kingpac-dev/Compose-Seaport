import React, { createContext, useCallback, useContext, useMemo, useRef, useState } from 'react';
import { AlertTriangle, CheckCircle2, Info, X, XCircle } from 'lucide-react';

export type ToastTone = 'success' | 'info' | 'warning' | 'error';

export interface ToastOptions {
  title?: string;
  message: string;
  tone?: ToastTone;
  durationMs?: number;
}

interface ToastItem extends Required<ToastOptions> {
  id: number;
}

interface ToastAPI {
  push: (opts: ToastOptions) => void;
  success: (message: string, title?: string) => void;
  info: (message: string, title?: string) => void;
  warning: (message: string, title?: string) => void;
  error: (message: string, title?: string) => void;
}

const ToastContext = createContext<ToastAPI | null>(null);

export function ToastProvider({ children }: { children: React.ReactNode }) {
  const [toasts, setToasts] = useState<ToastItem[]>([]);
  const seqRef = useRef(0);
  const timersRef = useRef<Map<number, number>>(new Map());

  const dismiss = useCallback((id: number) => {
    const timer = timersRef.current.get(id);
    if (timer) {
      window.clearTimeout(timer);
      timersRef.current.delete(id);
    }
    setToasts((prev) => prev.filter((t) => t.id !== id));
  }, []);

  const scheduleDismiss = useCallback(
    (id: number, ms: number) => {
      const existing = timersRef.current.get(id);
      if (existing) window.clearTimeout(existing);
      const handle = window.setTimeout(() => dismiss(id), ms);
      timersRef.current.set(id, handle);
    },
    [dismiss]
  );

  const push = useCallback(
    (opts: ToastOptions) => {
      const id = ++seqRef.current;
      const tone: ToastTone = opts.tone ?? 'info';
      const durationMs = opts.durationMs ?? (tone === 'error' ? 7000 : 4000);
      const item: ToastItem = {
        id,
        title: opts.title ?? '',
        message: opts.message,
        tone,
        durationMs,
      };
      setToasts((prev) => [...prev.slice(-3), item]);
      scheduleDismiss(id, durationMs);
    },
    [scheduleDismiss]
  );

  const api = useMemo<ToastAPI>(
    () => ({
      push,
      success: (message, title) => push({ message, title, tone: 'success' }),
      info: (message, title) => push({ message, title, tone: 'info' }),
      warning: (message, title) => push({ message, title, tone: 'warning', durationMs: 5500 }),
      error: (message, title) => push({ message, title, tone: 'error', durationMs: 7000 }),
    }),
    [push]
  );

  return (
    <ToastContext.Provider value={api}>
      {children}
      <div
        className="pointer-events-none fixed right-4 bottom-4 z-[70] flex w-full max-w-sm flex-col gap-2.5 sm:right-6 sm:bottom-6"
        aria-live="polite"
      >
        {toasts.map((item) => {
          const styles =
            item.tone === 'success'
              ? 'border-emerald-500/40 bg-slate-900/95 text-emerald-100'
              : item.tone === 'error'
              ? 'border-rose-500/45 bg-slate-900/95 text-rose-100'
              : item.tone === 'warning'
              ? 'border-amber-500/45 bg-slate-900/95 text-amber-100'
              : 'border-cyan-500/40 bg-slate-900/95 text-slate-100';
          const Icon =
            item.tone === 'success'
              ? CheckCircle2
              : item.tone === 'error'
              ? XCircle
              : item.tone === 'warning'
              ? AlertTriangle
              : Info;
          const iconColor =
            item.tone === 'success'
              ? 'text-emerald-400'
              : item.tone === 'error'
              ? 'text-rose-400'
              : item.tone === 'warning'
              ? 'text-amber-400'
              : 'text-cyan-400';

          return (
            <div
              key={item.id}
              role={item.tone === 'error' ? 'alert' : 'status'}
              onMouseEnter={() => {
                const t = timersRef.current.get(item.id);
                if (t) window.clearTimeout(t);
              }}
              onMouseLeave={() => scheduleDismiss(item.id, 2200)}
              className={`pointer-events-auto flex items-start gap-3 rounded-2xl border p-3.5 text-xs shadow-2xl backdrop-blur-md transition ${styles}`}
            >
              <Icon className={`mt-0.5 h-4 w-4 shrink-0 ${iconColor}`} />
              <div className="min-w-0 flex-1 space-y-0.5">
                {item.title && <div className="font-semibold text-slate-50">{item.title}</div>}
                <div className="break-words text-slate-200">{item.message}</div>
              </div>
              <button
                type="button"
                onClick={() => dismiss(item.id)}
                className="rounded-lg p-1 text-slate-400 hover:bg-slate-800 hover:text-slate-100 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-cyan-400/60"
                aria-label="Dismiss notification"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            </div>
          );
        })}
      </div>
    </ToastContext.Provider>
  );
}

export function useToast(): ToastAPI {
  const ctx = useContext(ToastContext);
  if (!ctx) {
    throw new Error('useToast must be used within ToastProvider');
  }
  return ctx;
}
