import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { FolderOpen, Play, RotateCw, ShieldAlert, Square, Terminal, Trash2 } from 'lucide-react';
import { apiFetch } from '../api/client';
import { VirtualizedLogViewer } from '../components/VirtualizedLogViewer';
import { WebTerminal } from '../components/WebTerminal';
import { useI18n } from '../i18n';

export function ResourcesPage() {
  const { t } = useI18n();
  const [tab, setTab] = useState<'containers' | 'images' | 'volumes' | 'networks'>('containers');
  const [inspectId, setInspectId] = useState('');
  const [inspectMode, setInspectMode] = useState<'logs' | 'terminal' | 'files' | ''>('');
  const [archivePath, setArchivePath] = useState('/');
  const [archiveRes, setArchiveRes] = useState<{ entries: Array<{ name: string; path: string; is_dir: boolean; size: number }>; content: string } | null>(null);
  const [scanResult, setScanResult] = useState<{ image: string; scanner: string; summary: string } | null>(null);
  const [netName, setNetName] = useState('');
  const [netInternal, setNetInternal] = useState(true);

  const ctrQ = useQuery({
    queryKey: ['containers'],
    queryFn: () => apiFetch<{ items: Array<{ id: string; names: string[]; image: string; state: string; status: string }>; docker_error?: string }>('/api/v1/resources/containers'),
  });
  const imgQ = useQuery({
    queryKey: ['images'],
    queryFn: () => apiFetch<{ items: Array<{ id: string; repo_tags: string[]; size: number }> }>('/api/v1/resources/images'),
    enabled: tab === 'images',
  });
  const volQ = useQuery({
    queryKey: ['volumes'],
    queryFn: () => apiFetch<{ items: Array<{ name: string; driver: string; mountpoint: string }> }>('/api/v1/resources/volumes'),
    enabled: tab === 'volumes',
  });
  const netQ = useQuery({
    queryKey: ['networks'],
    queryFn: () => apiFetch<{ items: Array<{ id: string; name: string; driver: string; internal: boolean }> }>('/api/v1/resources/networks'),
    enabled: tab === 'networks',
  });

  async function actContainer(id: string, action: string) {
    await apiFetch(`/api/v1/resources/containers/${id}/${action}`, { method: 'POST' });
    void ctrQ.refetch();
  }

  async function browseFiles(cid: string, p: string) {
    setInspectId(cid);
    setInspectMode('files');
    setArchivePath(p);
    const res = await apiFetch<typeof archiveRes>(`/api/v1/resources/containers/${cid}/files?path=${encodeURIComponent(p)}`);
    setArchiveRes(res);
  }

  async function scanImg(tag: string) {
    const res = await apiFetch<typeof scanResult>('/api/v1/security/scan-image', {
      method: 'POST',
      body: JSON.stringify({ image: tag }),
    });
    setScanResult(res);
  }

  async function createNetwork(e: React.FormEvent) {
    e.preventDefault();
    await apiFetch('/api/v1/resources/networks', {
      method: 'POST',
      body: JSON.stringify({ name: netName, driver: 'bridge', internal: netInternal }),
    });
    setNetName('');
    void netQ.refetch();
  }

  return (
    <div className="space-y-4">
      <h2 className="text-xl font-bold">{t.resources.title}</h2>
      {ctrQ.data?.docker_error && (
        <div className="rounded-lg border border-amber-500/30 bg-amber-500/10 p-3 text-xs text-amber-200">
          Docker Engine status: {ctrQ.data.docker_error}
        </div>
      )}

      <div className="flex gap-2">
        {(['containers', 'images', 'volumes', 'networks'] as const).map((k) => (
          <button
            key={k}
            type="button"
            onClick={() => setTab(k)}
            className={`rounded-lg px-3.5 py-2 text-xs font-semibold ${tab === k ? 'bg-cyan-500 text-slate-950' : 'bg-slate-800 text-slate-300'}`}
          >
            {t.resources[k]}
          </button>
        ))}
      </div>

      {tab === 'containers' && (
        <div className="space-y-4">
          <div className="seaport-card overflow-x-auto p-4">
            <table className="w-full text-left text-xs">
              <thead className="border-b border-slate-800 text-slate-400">
                <tr>
                  <th className="py-2">Name</th>
                  <th>Image</th>
                  <th>State</th>
                  <th className="text-right">Actions</th>
                </tr>
              </thead>
              <tbody>
                {(ctrQ.data?.items || []).map((c) => (
                  <tr key={c.id} className="border-b border-slate-900">
                    <td className="py-2.5 font-medium text-slate-200">{(c.names || []).join(', ') || c.id.slice(0, 12)}</td>
                    <td className="font-mono text-slate-400">{c.image}</td>
                    <td><span className="rounded bg-slate-800 px-2 py-0.5 text-cyan-300">{c.state}</span></td>
                    <td className="flex justify-end gap-1.5 py-2">
                      <button type="button" onClick={() => actContainer(c.id, 'start')} className="seaport-btn-secondary px-2 py-1"><Play className="h-3 w-3" /></button>
                      <button type="button" onClick={() => actContainer(c.id, 'stop')} className="seaport-btn-secondary px-2 py-1"><Square className="h-3 w-3" /></button>
                      <button type="button" onClick={() => actContainer(c.id, 'restart')} className="seaport-btn-secondary px-2 py-1"><RotateCw className="h-3 w-3" /></button>
                      <button type="button" onClick={() => { setInspectId(c.id); setInspectMode('logs'); }} className="seaport-btn-secondary px-2 py-1">Logs</button>
                      <button type="button" onClick={() => { setInspectId(c.id); setInspectMode('terminal'); }} className="seaport-btn-secondary px-2 py-1"><Terminal className="h-3 w-3" /></button>
                      <button type="button" onClick={() => browseFiles(c.id, '/')} className="seaport-btn-secondary px-2 py-1"><FolderOpen className="h-3 w-3" /></button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>

          {inspectId && inspectMode === 'logs' && <VirtualizedLogViewer ssePath={`/api/v1/resources/containers/${inspectId}/logs`} />}
          {inspectId && inspectMode === 'terminal' && <WebTerminal wsPath={`/api/v1/resources/containers/${inspectId}/terminal`} />}
          {inspectId && inspectMode === 'files' && archiveRes && (
            <div className="seaport-card p-4 text-xs">
              <div className="mb-2 flex items-center justify-between font-mono text-slate-300">
                <span>Archive Browser: {archivePath}</span>
              </div>
              <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                {(archiveRes.entries || []).slice(0, 30).map((e, idx) => (
                  <button
                    key={idx}
                    type="button"
                    onClick={() => browseFiles(inspectId, '/' + e.path)}
                    className="flex justify-between rounded border border-slate-800 bg-slate-950 px-3 py-1.5 text-left hover:bg-slate-800"
                  >
                    <span>{e.is_dir ? '📁 ' : '📄 '}{e.name}</span>
                    <span className="text-slate-500">{e.size} B</span>
                  </button>
                ))}
              </div>
              {archiveRes.content && (
                <pre className="mt-3 max-h-60 overflow-auto rounded border border-slate-800 bg-slate-950 p-3 font-mono text-emerald-300">
                  {archiveRes.content}
                </pre>
              )}
            </div>
          )}
        </div>
      )}

      {tab === 'images' && (
        <div className="seaport-card space-y-3 p-4 text-xs">
          {scanResult && (
            <div className="rounded-lg border border-cyan-500/30 bg-cyan-500/10 p-3 text-cyan-200">
              <strong>{scanResult.image}</strong> ({scanResult.scanner}): {scanResult.summary}
            </div>
          )}
          {(imgQ.data?.items || []).map((img) => {
            const tag = img.repo_tags?.[0] || img.id.slice(0, 19);
            return (
              <div key={img.id} className="flex items-center justify-between rounded-lg border border-slate-800 bg-slate-950/60 p-3">
                <div>
                  <div className="font-mono font-semibold text-slate-200">{tag}</div>
                  <div className="text-slate-500">{(img.size / (1024 * 1024)).toFixed(1)} MB</div>
                </div>
                <button type="button" onClick={() => scanImg(tag)} className="seaport-btn-secondary">
                  <ShieldAlert className="h-3.5 w-3.5" /> CVE Scan
                </button>
              </div>
            );
          })}
        </div>
      )}

      {tab === 'volumes' && (
        <div className="seaport-card space-y-2 p-4 text-xs">
          {(volQ.data?.items || []).map((v) => (
            <div key={v.name} className="flex items-center justify-between rounded-lg border border-slate-800 bg-slate-950/60 p-3">
              <div>
                <div className="font-semibold text-slate-200">{v.name} ({v.driver})</div>
                <div className="font-mono text-[11px] text-slate-500">{v.mountpoint}</div>
              </div>
              <button
                type="button"
                onClick={async () => {
                  await apiFetch(`/api/v1/resources/volumes/${v.name}`, { method: 'DELETE' });
                  void volQ.refetch();
                }}
                className="seaport-btn-secondary text-rose-300"
              >
                <Trash2 className="h-3.5 w-3.5" />
              </button>
            </div>
          ))}
        </div>
      )}

      {tab === 'networks' && (
        <div className="seaport-card space-y-4 p-4 text-xs">
          <form onSubmit={createNetwork} className="flex flex-wrap items-center gap-3">
            <input className="seaport-input max-w-xs" placeholder="network-name" required value={netName} onChange={(e) => setNetName(e.target.value)} />
            <label className="flex items-center gap-2 text-slate-300">
              <input type="checkbox" checked={netInternal} onChange={(e) => setNetInternal(e.target.checked)} />
              internal: true (Zero internet egress)
            </label>
            <button type="submit" className="seaport-btn-primary">{t.resources.createInternalNet}</button>
          </form>
          <div className="space-y-2">
            {(netQ.data?.items || []).map((n) => (
              <div key={n.id} className="flex items-center justify-between rounded-lg border border-slate-800 bg-slate-950/60 p-3">
                <div>
                  <span className="font-semibold text-slate-200">{n.name}</span>
                  <span className="ml-2 text-slate-500">driver: {n.driver}</span>
                  {n.internal && <span className="ml-2 rounded bg-indigo-500/20 px-2 py-0.5 text-indigo-300">internal: true</span>}
                </div>
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}
