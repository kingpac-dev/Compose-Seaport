import { useEffect, useMemo, useRef, useState } from 'react';
import { CornerDownLeft, Globe, Keyboard, Languages, Layers, Loader2, PlusCircle, RefreshCw, Search, Terminal, X, Zap } from 'lucide-react';
import { type EndpointItem, type StackItem } from '../api/client';
import { useI18n } from '../i18n';

export interface CommandPalettePageItem {
  key: string;
  label: string;
}

const CHORD_HINTS: Record<string, string> = {
  dashboard: 'G D',
  architecture: 'G A',
  stacks: 'G S',
  resources: 'G R',
  endpoints: 'G E',
  projects: 'G P',
  nodes: 'G N',
  registries: 'G G',
  portainer: 'G B',
  templates: 'G T',
  settings: 'G ,',
};

interface Props {
  open: boolean;
  onClose: () => void;
  pages: CommandPalettePageItem[];
  endpoints: EndpointItem[];
  stacks: StackItem[];
  stacksLoading?: boolean;
  onNavigatePage: (pageKey: string) => void;
  onSelectEndpoint: (endpointId: string) => void;
  onSelectStack: (stackId: string) => void;
  onToggleLocale?: () => void;
  onOpenShortcuts?: () => void;
  onRefreshAll?: () => void;
}

type FlatAction =
  | { kind: 'quick'; id: string; domId: string; action: () => void }
  | { kind: 'page'; id: string; domId: string; action: () => void }
  | { kind: 'endpoint'; id: string; domId: string; action: () => void }
  | { kind: 'stack'; id: string; domId: string; action: () => void };

export function CommandPalette({
  open,
  onClose,
  pages,
  endpoints,
  stacks,
  stacksLoading = false,
  onNavigatePage,
  onSelectEndpoint,
  onSelectStack,
  onToggleLocale,
  onOpenShortcuts,
  onRefreshAll,
}: Props) {
  const { locale } = useI18n();
  const isTH = locale === 'th';
  const [query, setQuery] = useState('');
  const [selectedIdx, setSelectedIdx] = useState(0);
  const itemRefs = useRef<Record<string, HTMLButtonElement | null>>({});

  useEffect(() => {
    if (!open) {
      setQuery('');
      setSelectedIdx(0);
    }
  }, [open]);

  const quickActions = useMemo(() => {
    const all = [
      ...(onToggleLocale
        ? [
            {
              key: 'locale',
              label: isTH ? 'สลับภาษา (EN / TH)' : 'Switch Language (EN / TH)',
              hint: isTH ? 'ปัจจุบัน: ไทย' : 'Current: EN',
              icon: <Languages className="h-3.5 w-3.5 text-violet-400" />,
              keywords: 'language locale th en thai english',
              run: () => onToggleLocale(),
            },
          ]
        : []),
      ...(onOpenShortcuts
        ? [
            {
              key: 'shortcuts',
              label: isTH ? 'เปิดคีย์ลัดแป้นพิมพ์' : 'Keyboard Shortcuts Reference',
              hint: '?',
              icon: <Keyboard className="h-3.5 w-3.5 text-cyan-400" />,
              keywords: 'shortcuts help hotkey keybind',
              run: () => onOpenShortcuts(),
            },
          ]
        : []),
      ...(onRefreshAll
        ? [
            {
              key: 'refresh',
              label: isTH ? 'รีเฟรชข้อมูล Control Plane ทั้งหมด' : 'Refresh All Control Plane Data',
              hint: 'Sync',
              icon: <RefreshCw className="h-3.5 w-3.5 text-emerald-400" />,
              keywords: 'refresh reload sync refetch cache',
              run: () => onRefreshAll(),
            },
          ]
        : []),
      {
        key: 'add-env',
        label: isTH ? 'เพิ่ม Environment ใหม่ (/endpoints)' : 'Add Environment (/endpoints)',
        hint: 'G E',
        icon: <PlusCircle className="h-3.5 w-3.5 text-sky-400" />,
        keywords: 'add environment wizard endpoint docker portainer',
        run: () => onNavigatePage('endpoints'),
      },
      {
        key: 'new-stack',
        label: isTH ? 'ไปที่ Stacks & Compose IDE' : 'Open Stacks & Compose IDE',
        hint: 'G S',
        icon: <Zap className="h-3.5 w-3.5 text-amber-400" />,
        keywords: 'create stack compose ide deploy yaml',
        run: () => onNavigatePage('stacks'),
      },
    ];
    return all;
  }, [isTH, onToggleLocale, onOpenShortcuts, onRefreshAll, onNavigatePage]);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    const match = (txt: string) => !q || txt.toLowerCase().includes(q);
    return {
      quick: quickActions.filter((qa) => match(qa.label) || match(qa.keywords)).slice(0, 5),
      pages: pages.filter((p) => match(p.label) || match(p.key)).slice(0, 8),
      endpoints: endpoints.filter((e) => match(e.name) || match(e.url) || match(e.env_type)).slice(0, 6),
      stacks: stacks.filter((s) => match(s.name) || match(s.project_slug) || match(s.status)).slice(0, 6),
    };
  }, [query, quickActions, pages, endpoints, stacks]);

  const flatItems = useMemo<FlatAction[]>(() => {
    const list: FlatAction[] = [];
    for (const qa of filtered.quick) {
      list.push({
        kind: 'quick',
        id: `qa:${qa.key}`,
        domId: `cmd-opt-qa-${qa.key}`,
        action: () => {
          onClose();
          qa.run();
        },
      });
    }
    for (const p of filtered.pages) {
      list.push({
        kind: 'page',
        id: `page:${p.key}`,
        domId: `cmd-opt-page-${p.key}`,
        action: () => {
          onNavigatePage(p.key);
          onClose();
        },
      });
    }
    for (const ep of filtered.endpoints) {
      list.push({
        kind: 'endpoint',
        id: `ep:${ep.id}`,
        domId: `cmd-opt-ep-${ep.id}`,
        action: () => {
          onSelectEndpoint(ep.id);
          onClose();
        },
      });
    }
    for (const st of filtered.stacks) {
      list.push({
        kind: 'stack',
        id: `stack:${st.id}`,
        domId: `cmd-opt-stack-${st.id}`,
        action: () => {
          onSelectStack(st.id);
          onClose();
        },
      });
    }
    return list;
  }, [filtered, onClose, onNavigatePage, onSelectEndpoint, onSelectStack]);

  const indexById = useMemo(() => {
    const map = new Map<string, number>();
    flatItems.forEach((item, idx) => map.set(item.id, idx));
    return map;
  }, [flatItems]);

  useEffect(() => {
    setSelectedIdx(0);
  }, [query, open]);

  const safeIdx = flatItems.length > 0 ? Math.min(selectedIdx, flatItems.length - 1) : 0;
  const activeItem = flatItems[safeIdx];
  const activeKey = activeItem?.id || '';

  useEffect(() => {
    if (!open || !activeKey) return;
    itemRefs.current[activeKey]?.scrollIntoView({ block: 'nearest' });
  }, [open, activeKey]);

  if (!open) return null;

  function handleKeyDown(e: React.KeyboardEvent<HTMLDivElement>) {
    if (flatItems.length === 0) return;
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      setSelectedIdx((prev) => (prev + 1) % flatItems.length);
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      setSelectedIdx((prev) => (prev - 1 + flatItems.length) % flatItems.length);
    } else if (e.key === 'Home') {
      e.preventDefault();
      setSelectedIdx(0);
    } else if (e.key === 'End') {
      e.preventDefault();
      setSelectedIdx(flatItems.length - 1);
    } else if (e.key === 'Enter') {
      const target = e.target as HTMLElement;
      if (target.tagName === 'INPUT') {
        e.preventDefault();
        activeItem?.action();
      }
    }
  }

  return (
    <div
      className="fixed inset-0 z-50 flex items-start justify-center bg-slate-950/80 p-4 pt-16 backdrop-blur-sm"
      onClick={onClose}
      onKeyDown={handleKeyDown}
      role="dialog"
      aria-modal="true"
      aria-label={isTH ? 'ค้นหาด่วน Quick Jump' : 'Quick Jump Command Palette'}
    >
      <div
        className="seaport-card w-full max-w-xl overflow-hidden border-cyan-500/40 shadow-2xl shadow-cyan-950/50"
        onClick={(e) => e.stopPropagation()}
      >
        <div className="flex items-center gap-2.5 border-b border-slate-800 px-4 py-3.5">
          <Search className="h-4 w-4 text-cyan-400" />
          <input
            autoFocus
            role="combobox"
            aria-expanded="true"
            aria-controls="cmd-palette-listbox"
            aria-activedescendant={activeItem?.domId}
            aria-label={isTH ? 'ค้นหาหน้า Environment หรือ Stack' : 'Jump to page, environment, or stack'}
            className="w-full bg-transparent text-sm text-slate-100 outline-none placeholder:text-slate-400"
            placeholder={isTH ? 'ค้นหาคำสั่ง, หน้า, Environment หรือ Stack...' : 'Search quick actions, pages, environments, or stacks...'}
            value={query}
            onChange={(e) => setQuery(e.target.value)}
          />
          {stacksLoading && (
            <span className="inline-flex items-center gap-1 rounded-full border border-cyan-500/30 bg-cyan-500/10 px-2 py-0.5 text-[10px] text-cyan-300">
              <Loader2 className="h-3 w-3 animate-spin" />
            </span>
          )}
          <button
            type="button"
            onClick={onClose}
            className="rounded-lg p-1 text-slate-400 hover:bg-slate-800 hover:text-slate-200 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-cyan-400/60"
            title="Close (Esc)"
            aria-label="Close"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div id="cmd-palette-listbox" role="listbox" className="max-h-96 divide-y divide-slate-800/80 overflow-y-auto text-xs">
          {filtered.quick.length > 0 && (
            <div className="p-2">
              <div className="px-2 py-1 text-[10px] font-semibold uppercase tracking-wider text-slate-400">
                {isTH ? 'คำสั่งด่วน' : 'Quick Actions'}
              </div>
              {filtered.quick.map((qa) => {
                const key = `qa:${qa.key}`;
                const selected = activeKey === key;
                const flatIdx = indexById.get(key);
                return (
                  <button
                    key={qa.key}
                    id={`cmd-opt-qa-${qa.key}`}
                    ref={(el) => {
                      itemRefs.current[key] = el;
                    }}
                    type="button"
                    role="option"
                    aria-selected={selected}
                    onMouseEnter={() => {
                      if (typeof flatIdx === 'number') setSelectedIdx(flatIdx);
                    }}
                    onClick={() => {
                      onClose();
                      qa.run();
                    }}
                    className={`flex w-full items-center justify-between rounded-xl px-3 py-2 text-left transition focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-cyan-400/60 ${
                      selected
                        ? 'bg-cyan-500/15 text-cyan-200'
                        : 'text-slate-200 hover:bg-cyan-500/10 hover:text-cyan-300'
                    }`}
                  >
                    <span className="flex items-center gap-2 font-medium">
                      {qa.icon} {qa.label}
                    </span>
                    <kbd className="seaport-kbd text-[10px]">{qa.hint}</kbd>
                  </button>
                );
              })}
            </div>
          )}

          {filtered.pages.length > 0 && (
            <div className="p-2">
              <div className="px-2 py-1 text-[10px] font-semibold uppercase tracking-wider text-slate-400">
                {isTH ? 'นำทาง' : 'Navigation'}
              </div>
              {filtered.pages.map((p) => {
                const key = `page:${p.key}`;
                const selected = activeKey === key;
                const flatIdx = indexById.get(key);
                const chord = CHORD_HINTS[p.key];
                return (
                  <button
                    key={p.key}
                    id={`cmd-opt-page-${p.key}`}
                    ref={(el) => {
                      itemRefs.current[key] = el;
                    }}
                    type="button"
                    role="option"
                    aria-selected={selected}
                    onMouseEnter={() => {
                      if (typeof flatIdx === 'number') setSelectedIdx(flatIdx);
                    }}
                    onClick={() => {
                      onNavigatePage(p.key);
                      onClose();
                    }}
                    className={`flex w-full items-center justify-between rounded-xl px-3 py-2 text-left transition focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-cyan-400/60 ${
                      selected
                        ? 'bg-cyan-500/15 text-cyan-200'
                        : 'text-slate-200 hover:bg-cyan-500/10 hover:text-cyan-300'
                    }`}
                  >
                    <span className="flex items-center gap-2 font-medium">
                      <Terminal className="h-3.5 w-3.5 text-cyan-400" /> {p.label}
                    </span>
                    <span className="flex items-center gap-2">
                      {chord && <kbd className="seaport-kbd text-[10px]">{chord}</kbd>}
                      <span className="font-mono text-[10px] text-slate-400">/{p.key === 'dashboard' ? '' : p.key}</span>
                    </span>
                  </button>
                );
              })}
            </div>
          )}

          {filtered.endpoints.length > 0 && (
            <div className="p-2">
              <div className="px-2 py-1 text-[10px] font-semibold uppercase tracking-wider text-slate-400">
                {isTH ? 'สลับ Environment' : 'Switch Environment'}
              </div>
              {filtered.endpoints.map((ep) => {
                const key = `ep:${ep.id}`;
                const selected = activeKey === key;
                const flatIdx = indexById.get(key);
                return (
                  <button
                    key={ep.id}
                    id={`cmd-opt-ep-${ep.id}`}
                    ref={(el) => {
                      itemRefs.current[key] = el;
                    }}
                    type="button"
                    role="option"
                    aria-selected={selected}
                    onMouseEnter={() => {
                      if (typeof flatIdx === 'number') setSelectedIdx(flatIdx);
                    }}
                    onClick={() => {
                      onSelectEndpoint(ep.id);
                      onClose();
                    }}
                    className={`flex w-full items-center justify-between rounded-xl px-3 py-2 text-left transition focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-cyan-400/60 ${
                      selected
                        ? 'bg-cyan-500/15 text-cyan-200'
                        : 'text-slate-200 hover:bg-cyan-500/10 hover:text-cyan-300'
                    }`}
                  >
                    <span className="flex items-center gap-2 font-medium">
                      <Globe className="h-3.5 w-3.5 text-sky-400" /> {ep.name}
                    </span>
                    <span className="font-mono text-[10px] text-slate-400">{ep.env_type} • {ep.status}</span>
                  </button>
                );
              })}
            </div>
          )}

          {filtered.stacks.length > 0 && (
            <div className="p-2">
              <div className="px-2 py-1 text-[10px] font-semibold uppercase tracking-wider text-slate-400">
                {isTH ? 'เปิด Stack IDE' : 'Open Stack IDE'}
              </div>
              {filtered.stacks.map((st) => {
                const key = `stack:${st.id}`;
                const selected = activeKey === key;
                const flatIdx = indexById.get(key);
                return (
                  <button
                    key={st.id}
                    id={`cmd-opt-stack-${st.id}`}
                    ref={(el) => {
                      itemRefs.current[key] = el;
                    }}
                    type="button"
                    role="option"
                    aria-selected={selected}
                    onMouseEnter={() => {
                      if (typeof flatIdx === 'number') setSelectedIdx(flatIdx);
                    }}
                    onClick={() => {
                      onSelectStack(st.id);
                      onClose();
                    }}
                    className={`flex w-full items-center justify-between rounded-xl px-3 py-2 text-left transition focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-cyan-400/60 ${
                      selected
                        ? 'bg-cyan-500/15 text-cyan-200'
                        : 'text-slate-200 hover:bg-cyan-500/10 hover:text-cyan-300'
                    }`}
                  >
                    <span className="flex items-center gap-2 font-medium">
                      <Layers className="h-3.5 w-3.5 text-emerald-400" /> {st.project_slug}/{st.name}
                    </span>
                    <span className="font-mono text-[10px] text-slate-400">{st.status}</span>
                  </button>
                );
              })}
            </div>
          )}

          {flatItems.length === 0 && (
            <div className="p-6 text-center text-slate-400">
              {isTH ? 'ไม่พบหน้า, Environment หรือ Stack ที่ตรงกัน' : 'No matching pages, environments, or stacks.'}
            </div>
          )}
        </div>

        <div className="flex items-center justify-between border-t border-slate-800 bg-slate-950/60 px-4 py-2 text-[10px] text-slate-400">
          <div className="flex items-center gap-3">
            <span className="flex items-center gap-1"><kbd className="seaport-kbd">↑↓</kbd> {isTH ? 'เลื่อน' : 'Navigate'}</span>
            <span className="flex items-center gap-1"><kbd className="seaport-kbd"><CornerDownLeft className="inline h-2.5 w-2.5" /></kbd> {isTH ? 'เปิด' : 'Open'}</span>
            <span className="flex items-center gap-1"><kbd className="seaport-kbd">Esc</kbd> {isTH ? 'ปิด' : 'Close'}</span>
          </div>
          <span className="font-mono text-slate-400 tabular-nums">{flatItems.length} {isTH ? 'รายการ' : 'results'}</span>
        </div>
      </div>
    </div>
  );
}
