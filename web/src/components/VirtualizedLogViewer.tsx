import { useEffect, useRef, useState } from 'react';
import { useVirtualizer } from '@tanstack/react-virtual';
import { buildAuthSSEURL, type LogEvent } from '../api/client';

interface VirtualizedLogViewerProps {
  ssePath: string;
  height?: number;
}

// VirtualizedLogViewer connects over SSE (with Last-Event-ID support via EventSource)
// and renders pure text nodes only (never dangerouslySetInnerHTML) to guarantee XSS safety.
export function VirtualizedLogViewer({ ssePath, height = 380 }: VirtualizedLogViewerProps) {
  const [logs, setLogs] = useState<LogEvent[]>([]);
  const [connected, setConnected] = useState(false);
  const parentRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    setLogs([]);
    const url = buildAuthSSEURL(ssePath);
    const es = new EventSource(url, { withCredentials: true });
    es.onopen = () => setConnected(true);
    es.onerror = () => setConnected(false);
    es.addEventListener('log', (ev) => {
      try {
        const parsed = JSON.parse((ev as MessageEvent).data) as LogEvent;
        setLogs((prev) => (prev.length > 5000 ? [...prev.slice(-4500), parsed] : [...prev, parsed]));
      } catch {
        // Ignore malformed frame
      }
    });
    return () => {
      es.close();
      setConnected(false);
    };
  }, [ssePath]);

  const virtualizer = useVirtualizer({
    count: logs.length,
    getScrollElement: () => parentRef.current,
    estimateSize: () => 22,
    overscan: 15,
  });

  useEffect(() => {
    if (logs.length > 0) {
      virtualizer.scrollToIndex(logs.length - 1, { align: 'end' });
    }
  }, [logs.length, virtualizer]);

  return (
    <div className="rounded-lg border border-slate-800 bg-slate-950">
      <div className="flex items-center justify-between border-b border-slate-800 px-3 py-1.5 text-xs text-slate-400">
        <span className="flex items-center gap-2">
          <span className={`h-2 w-2 rounded-full ${connected ? 'bg-emerald-400' : 'bg-amber-400'}`} />
          {connected ? 'SSE Connected (Last-Event-ID)' : 'Connecting / Idle'}
        </span>
        <div className="flex items-center gap-3">
          <span>{logs.length} lines</span>
          <button
            type="button"
            onClick={() => setLogs([])}
            className="rounded border border-slate-700 px-2 py-0.5 text-slate-300 hover:bg-slate-800"
          >
            Clear
          </button>
        </div>
      </div>
      <div
        ref={parentRef}
        style={{ height }}
        className="overflow-auto font-mono text-xs leading-5"
      >
        {logs.length === 0 ? (
          <div className="p-4 text-slate-500">Waiting for log events...</div>
        ) : (
          <div style={{ height: virtualizer.getTotalSize(), position: 'relative', width: '100%' }}>
            {virtualizer.getVirtualItems().map((row) => {
              const item = logs[row.index];
              const color =
                item.stream === 'stderr'
                  ? 'text-rose-300'
                  : item.stream === 'system'
                  ? 'text-cyan-300'
                  : 'text-slate-200';
              return (
                <div
                  key={row.key}
                  style={{
                    position: 'absolute',
                    top: 0,
                    left: 0,
                    width: '100%',
                    transform: `translateY(${row.start}px)`,
                  }}
                  className={`flex gap-2 px-3 whitespace-pre ${color}`}
                >
                  <span className="w-12 shrink-0 select-none text-slate-600">#{item.seq_id}</span>
                  <span className="w-14 shrink-0 select-none text-slate-500">[{item.stream}]</span>
                  <span>{item.line}</span>
                </div>
              );
            })}
          </div>
        )}
      </div>
    </div>
  );
}
