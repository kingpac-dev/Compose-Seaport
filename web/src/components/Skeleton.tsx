import { Anchor } from 'lucide-react';

export function BootSplash({ label = 'Connecting Control Plane...' }: { label?: string }) {
  return (
    <div className="seaport-canvas flex min-h-screen flex-col items-center justify-center gap-4 p-6 text-slate-200">
      <div className="flex h-12 w-12 items-center justify-center rounded-2xl border border-cyan-500/40 bg-cyan-500/15 text-cyan-400 shadow-lg shadow-cyan-500/20">
        <Anchor className="h-6 w-6 animate-pulse" />
      </div>
      <div className="text-center">
        <div className="text-sm font-bold tracking-tight text-slate-100">Compose Seaport</div>
        <div className="mt-1 text-xs text-slate-400">{label}</div>
      </div>
    </div>
  );
}

export function StatCardsSkeleton({ count = 4 }: { count?: number }) {
  return (
    <div className="grid grid-cols-2 gap-4 sm:grid-cols-4">
      {Array.from({ length: count }).map((_, i) => (
        <div key={i} className="seaport-card space-y-3 p-4">
          <div className="seaport-skeleton h-3 w-24" />
          <div className="seaport-skeleton h-7 w-16" />
        </div>
      ))}
    </div>
  );
}

export function TableRowsSkeleton({ rows = 5, cols = 5 }: { rows?: number; cols?: number }) {
  return (
    <>
      {Array.from({ length: rows }).map((_, r) => (
        <tr key={r} className="border-b border-slate-900">
          {Array.from({ length: cols }).map((__, c) => (
            <td key={c} className="py-3 pr-3">
              <div className="seaport-skeleton h-4 w-full max-w-[140px]" />
            </td>
          ))}
        </tr>
      ))}
    </>
  );
}

export function EditorSkeleton() {
  return (
    <div className="grid grid-cols-1 gap-4 lg:grid-cols-3">
      <div className="seaport-skeleton h-[420px] lg:col-span-2" />
      <div className="seaport-skeleton h-[420px]" />
    </div>
  );
}

export function PageSkeleton() {
  return (
    <div className="space-y-5">
      <div className="flex items-center justify-between gap-4">
        <div className="space-y-2">
          <div className="seaport-skeleton h-6 w-56" />
          <div className="seaport-skeleton h-3.5 w-80" />
        </div>
        <div className="seaport-skeleton h-9 w-32" />
      </div>
      <StatCardsSkeleton count={4} />
      <div className="seaport-card space-y-3 p-5">
        <div className="seaport-skeleton h-4 w-40" />
        <div className="seaport-skeleton h-10 w-full" />
        <div className="seaport-skeleton h-10 w-full" />
        <div className="seaport-skeleton h-10 w-5/6" />
      </div>
    </div>
  );
}
