import { useEffect } from 'react';
import { Keyboard, X } from 'lucide-react';
import { useI18n } from '../i18n';

interface Props {
  open: boolean;
  onClose: () => void;
}

export function ShortcutHelpModal({ open, onClose }: Props) {
  const { t } = useI18n();

  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.preventDefault();
        onClose();
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [open, onClose]);

  if (!open) return null;

  const groups = [
    {
      title: t.shortcuts.globalTitle,
      rows: [
        { keys: ['Ctrl', 'K'], label: t.shortcuts.cmdPalette },
        { keys: ['/'], label: t.shortcuts.focusSearch },
        { keys: ['?'], label: t.shortcuts.toggleHelp },
        { keys: ['Esc'], label: t.shortcuts.closeOverlay },
        { keys: ['Ctrl', 'S'], label: t.shortcuts.saveIde },
      ],
    },
    {
      title: t.shortcuts.navTitle,
      rows: [
        { keys: ['G', 'D'], label: t.nav.dashboard },
        { keys: ['G', 'A'], label: t.nav.architecture },
        { keys: ['G', 'S'], label: t.nav.stacks },
        { keys: ['G', 'R'], label: t.nav.resources },
        { keys: ['G', 'E'], label: t.nav.endpoints },
        { keys: ['G', 'P'], label: t.nav.projects },
        { keys: ['G', 'N'], label: t.nav.nodes },
        { keys: ['G', 'G'], label: t.nav.registries },
        { keys: ['G', 'B'], label: t.nav.portainer },
        { keys: ['G', 'T'], label: t.nav.templates },
        { keys: ['G', ','], label: t.nav.settings },
      ],
    },
  ];

  return (
    <div
      className="fixed inset-0 z-[75] flex items-center justify-center bg-slate-950/80 p-4 backdrop-blur-sm"
      role="dialog"
      aria-modal="true"
      aria-label={t.shortcuts.title}
      onClick={(e) => {
        if (e.target === e.currentTarget) onClose();
      }}
    >
      <div className="seaport-card w-full max-w-2xl space-y-4 border-slate-700/90 p-5 shadow-2xl">
        <div className="flex items-center justify-between border-b border-slate-800 pb-3">
          <div className="flex items-center gap-2 text-sm font-bold text-slate-100">
            <Keyboard className="h-4 w-4 text-cyan-400" />
            {t.shortcuts.title}
          </div>
          <button
            type="button"
            onClick={onClose}
            className="rounded-lg p-1 text-slate-400 hover:bg-slate-800 hover:text-slate-100"
            aria-label="Close shortcuts"
          >
            <X className="h-4 w-4" />
          </button>
        </div>

        <div className="grid grid-cols-1 gap-5 sm:grid-cols-2">
          {groups.map((grp) => (
            <div key={grp.title} className="space-y-2">
              <div className="text-[11px] font-semibold uppercase tracking-wider text-slate-400">{grp.title}</div>
              <div className="space-y-1.5">
                {grp.rows.map((r) => (
                  <div
                    key={r.label}
                    className="flex items-center justify-between rounded-xl border border-slate-800/80 bg-slate-950/70 px-3 py-1.5 text-xs"
                  >
                    <span className="text-slate-200">{r.label}</span>
                    <span className="flex items-center gap-1">
                      {r.keys.map((k, idx) => (
                        <kbd key={idx} className="seaport-kbd">
                          {k}
                        </kbd>
                      ))}
                    </span>
                  </div>
                ))}
              </div>
            </div>
          ))}
        </div>
      </div>
    </div>
  );
}
