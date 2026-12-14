import { useEffect, useRef } from 'react';
import { Terminal } from '@xterm/xterm';
import { FitAddon } from '@xterm/addon-fit';
import { WebLinksAddon } from '@xterm/addon-web-links';
import { buildAuthWSURL } from '../api/client';

interface WebTerminalProps {
  wsPath: string;
  height?: string;
}

// WebTerminal speaks Compose Seaport's binary PTY protocol:
// 0x00 + raw bytes (stdin/stdout), 0x01 + JSON {"cols": N, "rows": M}.
export function WebTerminal({ wsPath, height = '400px' }: WebTerminalProps) {
  const hostRef = useRef<HTMLDivElement | null>(null);

  useEffect(() => {
    if (!hostRef.current) return;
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
    term.open(hostRef.current);
    fitAddon.fit();

    const ws = new WebSocket(buildAuthWSURL(wsPath));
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
      term.writeln('\x1b[36m[Compose Seaport Web Terminal connected]\x1b[0m');
      sendResize();
    };
    ws.onmessage = (ev) => {
      const bytes = new Uint8Array(ev.data as ArrayBuffer);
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

    const onWinResize = () => {
      fitAddon.fit();
      sendResize();
    };
    window.addEventListener('resize', onWinResize);

    return () => {
      window.removeEventListener('resize', onWinResize);
      dataSub.dispose();
      ws.close();
      term.dispose();
    };
  }, [wsPath]);

  return (
    <div
      ref={hostRef}
      style={{ height }}
      className="w-full overflow-hidden rounded-lg border border-slate-800 bg-slate-950 p-2"
    />
  );
}
