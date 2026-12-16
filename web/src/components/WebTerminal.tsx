import { useEffect, useMemo, useRef, useState } from 'react';
import '@xterm/xterm/css/xterm.css';
import { Terminal } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import { WebLinksAddon } from '@xterm/addon-web-links';
import { buildAuthWSURL } from '../api/client';

interface WebTerminalProps {
  wsPath: string;
  height?: string;
}

function withShellQuery(wsPath: string, shell: string): string {
  const qIdx = wsPath.indexOf('?');
  const base = qIdx >= 0 ? wsPath.slice(0, qIdx) : wsPath;
  const params = new URLSearchParams(qIdx >= 0 ? wsPath.slice(qIdx + 1) : '');
  params.set('shell', shell);
  return `${base}?${params.toString()}`;
}

// WebTerminal speaks Compose Seaport's binary PTY protocol:
// 0x00 + raw bytes (stdin/stdout), 0x01 + JSON {"cols": N, "rows": M}.
export function WebTerminal({ wsPath, height = '400px' }: WebTerminalProps) {
  const hostRef = useRef<HTMLDivElement | null>(null);
  const [shell, setShell] = useState<'/bin/sh' | '/bin/bash'>('/bin/sh');
  const [reconnectTick, setReconnectTick] = useState(0);
  const effectivePath = useMemo(() => withShellQuery(wsPath, shell), [wsPath, shell]);

  useEffect(() => {
    const el = hostRef.current;
    if (!el) return;
    const term = new Terminal({
      cursorBlink: true,
      fontSize: 13,
      theme: {
        background: '#020617',
        foreground: '#e2e8f0',
      },
    });
    const fitAddon = new FitAddon();
    term.loadAddon(fitAddon);
    term.loadAddon(new WebLinksAddon());
    term.open(el);
    try {
      fitAddon.fit();
    } catch {
      // Host may not have measurable layout yet
    }

    const ws = new WebSocket(buildAuthWSURL(effectivePath));
    ws.binaryType = 'arraybuffer';

    const sendResize = () => {
      if (ws.readyState !== WebSocket.OPEN) return;
      const payload = JSON.stringify({ cols: term.cols, rows: term.rows });
      const enc = new TextEncoder().encode(payload);
      const frame = new Uint8Array(1 + enc.length);
      frame[0] = 0x01;
      frame.set(enc, 1);
      ws.send(frame);
    };

    ws.onopen = () => {
      try {
        fitAddon.fit();
      } catch {
        // Ignore resize race
      }
      term.writeln(`\x1b[36m[Compose Seaport Web Terminal connected (${shell})]\x1b[0m`);
      sendResize();
    };
    ws.onmessage = (ev) => {
      if (!(ev.data instanceof ArrayBuffer)) return;
      const bytes = new Uint8Array(ev.data);
      if (bytes.length > 1 && bytes[0] === 0x00) {
        term.write(bytes.slice(1));
      }
    };
    ws.onerror = () => {
      term.writeln('\r\n\x1b[31m[WebSocket error — ensure container is running and Docker Engine is active]\x1b[0m');
    };
    ws.onclose = () => {
      term.writeln('\r\n\x1b[33m[Session closed]\x1b[0m');
    };

    const dataSub = term.onData((text) => {
      if (ws.readyState !== WebSocket.OPEN) return;
      const enc = new TextEncoder().encode(text);
      const frame = new Uint8Array(1 + enc.length);
      frame[0] = 0x00;
      frame.set(enc, 1);
      ws.send(frame);
    });

    const fitAndSync = () => {
      try {
        fitAddon.fit();
        sendResize();
      } catch {
        // Ignore collapsed container size
      }
    };

    const ro = typeof ResizeObserver !== 'undefined' ? new ResizeObserver(fitAndSync) : null;
    ro?.observe(el);
    window.addEventListener('resize', fitAndSync);

    return () => {
      ro?.disconnect();
      window.removeEventListener('resize', fitAndSync);
      dataSub.dispose();
      ws.onopen = null;
      ws.onmessage = null;
      ws.onerror = null;
      ws.onclose = null;
      if (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING) {
        ws.close();
      }
      term.dispose();
    };
  }, [effectivePath, shell, reconnectTick]);

  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-slate-400">
        <div className="flex items-center gap-2">
          <span>Shell</span>
          <select
            value={shell}
            onChange={(e) => setShell(e.target.value as '/bin/sh' | '/bin/bash')}
            className="rounded border border-slate-700 bg-slate-900 px-2 py-1 text-xs text-slate-200"
          >
            <option value="/bin/sh">/bin/sh</option>
            <option value="/bin/bash">/bin/bash</option>
          </select>
        </div>
        <button
          type="button"
          onClick={() => setReconnectTick((n) => n + 1)}
          className="rounded border border-slate-700 px-2.5 py-1 text-slate-300 hover:bg-slate-800"
        >
          Reconnect
        </button>
      </div>
      <div
        ref={hostRef}
        style={{ height }}
        className="w-full overflow-hidden rounded-lg border border-slate-800 bg-slate-950 p-2"
      />
    </div>
  );
}

export default WebTerminal;
