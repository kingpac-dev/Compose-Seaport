import { useEffect, useMemo, useRef, useState } from 'react';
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
  const [status, setStatus] = useState<'connecting' | 'connected' | 'error'>('connecting');
  const [follow, setFollow] = useState(true);
  const [filterText, setFilterText] = useState('');
  const [reconnectTick, setReconnectTick] = useState(0);
  const parentRef = useRef<HTMLDivElement | null>(null);
  const seenRef = useRef<Set<number>>(new Set());

  useEffect(() => {
    setLogs([]);
    seenRef.current = new Set();
    setStatus('connecting');
    const url = buildAuthSSEURL(ssePath);
    const es = new EventSource(url, { withCredentials: true });
    es.onopen = () => setStatus('connected');
    es.onerror = () => setStatus('error');
    es.addEventListener('log', (ev) => {
      try {
        const parsed = JSON.parse((ev as MessageEvent).data) as LogEvent;
        if (typeof parsed.seq_id === 'number') {
          if (seenRef.current.has(parsed.seq_id)) return;
          seenRef.current.add(parsed.seq_id);
          if (seenRef.current.size > 10000) {
            const first = seenRef.current.values().next().value;
            if (typeof first === 'number') seenRef.current.delete(first);
          }
        }
        setLogs((prev) => (prev.length > 5000 ? [...prev.slice(-4500), parsed] : [...prev, parsed]));
      } catch {
        // Ignore malformed frame
      }
    });
    return () => {
      es.close();
      setStatus('connecting');
    };
  }, [ssePath, reconnectTick]);

  const filteredLogs = useMemo(() => {
    const q = filterText.trim().toLowerCase();
    if (!q) return logs;
    return logs.filter(
      (item) =>
        (item.line || '').toLowerCase().includes(q) ||
        (item.stream || '').toLowerCase().includes(q) ||
        String(item.seq_id ?? '').includes(q)
    );
  }, [logs, filterText]);

  const virtualizer = useVirtualizer({
    count: filteredLogs.length,
    getScrollElement: () => parentRef.current,
    estimateSize: () => 22,
    overscan: 15,
  });

  useEffect(() => {
    if (follow && filteredLogs.length > 0) {
      virtualizer.scrollToIndex(filteredLogs.length - 1, { align: 'end' });
    }
  }, [follow, filteredLogs.length, virtualizer]);

  const dotClass =
    status === 'connected'
      ? 'bg-emerald-400'
      : status === 'error'
      ? 'bg-rose-400'
      : 'bg-amber-400';
  const statusLabel =
    status === 'connected'
      ? 'SSE Connected (Last-Event-ID)'
      : status === 'error'
      ? 'Disconnected / Error'
      : 'Connecting / Idle';

  return (
    <div className="rounded-lg border border-slate-800 bg-slate-950">
      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-800 px-3 py-1.5 text-xs text-slate-400">
        <span className="flex items-center gap-2">
          <span className={`h-2 w-2 rounded-full ${dotClass}`} />
          {statusLabel}
        </span>
        <div className="flex flex-wrap items-center gap-2">
          <input
            value={filterText}
            onChange={(e) => setFilterText(e.target.value)}
            placeholder="Filter logs..."
            className="w-36 rounded border border-slate-700 bg-slate-900 px-2 py-0.5 text-xs text-slate-200 placeholder:text-slate-500"
          />
          <span>
            {filteredLogs.length}
            {filterText.trim() ? ` / ${logs.length}` : ''} lines
          </span>
          <button
            type="button"
            onClick={() => setFollow((v) => !v)}
            className={`rounded border px-2 py-0.5 ${
              follow
                ? 'border-cyan-500/40 bg-cyan-950/40 text-cyan-200'
                : 'border-slate-700 text-slate-300 hover:bg-slate-800'
            }`}
          >
            {follow ? 'Follow' : 'Paused'}
          </button>
          <button
            type="button"
            onClick={() => setReconnectTick((n) => n + 1)}
            className="rounded border border-slate-700 px-2 py-0.5 text-slate-300 hover:bg-slate-800"
          >
            Reconnect
          </button>
          <button
            type="button"
            onClick={() => {
              seenRef.current = new Set();
              setLogs([]);
            }}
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
        {filteredLogs.length === 0 ? (
          <div className="p-4 text-slate-500">
            {logs.length > 0 ? 'No matching log lines.' : 'Waiting for log events...'}
          </div>
        ) : (
          <div style={{ height: virtualizer.getTotalSize(), position: 'relative', width: '100%' }}>
            {virtualizer.getVirtualItems().map((row) => {
              const item = filteredLogs[row.index];
              if (!item) return null;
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

export default VirtualizedLogViewer;
