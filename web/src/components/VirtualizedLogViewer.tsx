import { useEffect, useMemo, useRef, useState } from 'react';
import { useVirtualizer } from '@tanstack/react-virtual';
import { Check, Copy, Download } from 'lucide-react';
import { buildAuthSSEURL, type LogEvent } from '../api/client';
import { copyToClipboard } from '../api/clipboard';

interface VirtualizedLogViewerProps {
  ssePath: string;
  height?: number;
}

type StreamFilter = 'all' | 'stdout' | 'stderr' | 'system';

// VirtualizedLogViewer connects over SSE (with Last-Event-ID support via EventSource)
// and renders pure text nodes only (never dangerouslySetInnerHTML) to guarantee XSS safety.
export function VirtualizedLogViewer({ ssePath, height = 380 }: VirtualizedLogViewerProps) {
  const [logs, setLogs] = useState<LogEvent[]>([]);
  const [status, setStatus] = useState<'connecting' | 'connected' | 'error'>('connecting');
  const [follow, setFollow] = useState(true);
  const [filterText, setFilterText] = useState('');
  const [streamFilter, setStreamFilter] = useState<StreamFilter>('all');
  const [copied, setCopied] = useState(false);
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
    return logs.filter((item) => {
      if (streamFilter !== 'all' && item.stream !== streamFilter) return false;
      if (!q) return true;
      return (
        (item.line || '').toLowerCase().includes(q) ||
        (item.stream || '').toLowerCase().includes(q) ||
        String(item.seq_id ?? '').includes(q)
      );
    });
  }, [logs, filterText, streamFilter]);

  async function handleCopyLogs() {
    if (filteredLogs.length === 0) return;
    const text = filteredLogs.map((l) => `#${l.seq_id} [${l.stream}] ${l.line}`).join('\n');
    const ok = await copyToClipboard(text);
    if (ok) {
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1800);
    }
  }

  function handleDownloadLogs() {
    if (filteredLogs.length === 0) return;
    const text = filteredLogs.map((l) => `#${l.seq_id} [${l.stream}] ${l.line}`).join('\n');
    const blob = new Blob([text], { type: 'text/plain;charset=utf-8' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `seaport-logs-${new Date().toISOString().replace(/[:.]/g, '-')}.log`;
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    URL.revokeObjectURL(url);
  }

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
        <div className="flex flex-wrap items-center gap-2">
          <span className="flex items-center gap-2">
            <span className={`h-2 w-2 rounded-full ${dotClass}`} />
            {statusLabel}
          </span>
          <div className="flex items-center rounded border border-slate-800 bg-slate-900/70 p-0.5 text-[11px]">
            {(['all', 'stdout', 'stderr', 'system'] as const).map((st) => (
              <button
                key={st}
                type="button"
                onClick={() => setStreamFilter(st)}
                className={`rounded px-1.5 py-0.5 font-medium transition focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-cyan-400/60 ${
                  streamFilter === st
                    ? 'bg-cyan-500/20 text-cyan-200'
                    : 'text-slate-400 hover:text-slate-200'
                }`}
              >
                {st}
              </button>
            ))}
          </div>
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          <input
            value={filterText}
            onChange={(e) => setFilterText(e.target.value)}
            placeholder="Filter logs..."
            className="w-36 rounded border border-slate-700 bg-slate-900 px-2 py-0.5 text-xs text-slate-200 placeholder:text-slate-400 focus:outline-none focus-visible:ring-2 focus-visible:ring-cyan-400/60"
          />
          <span className="tabular-nums text-[11px] text-slate-400">
            {filteredLogs.length}
            {filterText.trim() || streamFilter !== 'all' ? ` / ${logs.length}` : ''} lines
          </span>
          <button
            type="button"
            onClick={() => void handleCopyLogs()}
            disabled={filteredLogs.length === 0}
            className="inline-flex items-center gap-1 rounded border border-slate-700 px-2 py-0.5 text-slate-300 hover:bg-slate-800 disabled:opacity-40 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-cyan-400/60"
            title="Copy visible logs"
          >
            {copied ? <Check className="h-3 w-3 text-emerald-400" /> : <Copy className="h-3 w-3" />}
            {copied ? 'Copied' : 'Copy'}
          </button>
          <button
            type="button"
            onClick={handleDownloadLogs}
            disabled={filteredLogs.length === 0}
            className="inline-flex items-center gap-1 rounded border border-slate-700 px-2 py-0.5 text-slate-300 hover:bg-slate-800 disabled:opacity-40 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-cyan-400/60"
            title="Download .log"
          >
            <Download className="h-3 w-3" /> .log
          </button>
          <button
            type="button"
            onClick={() => setFollow((v) => !v)}
            className={`rounded border px-2 py-0.5 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-cyan-400/60 ${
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
            className="rounded border border-slate-700 px-2 py-0.5 text-slate-300 hover:bg-slate-800 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-cyan-400/60"
          >
            Reconnect
          </button>
          <button
            type="button"
            onClick={() => {
              seenRef.current = new Set();
              setLogs([]);
            }}
            className="rounded border border-slate-700 px-2 py-0.5 text-slate-300 hover:bg-slate-800 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-cyan-400/60"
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
          <div className="p-4 text-slate-400">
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
                  <span className="w-12 shrink-0 select-none text-slate-500 tabular-nums">#{item.seq_id}</span>
                  <span className="w-14 shrink-0 select-none text-slate-400">[{item.stream}]</span>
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
