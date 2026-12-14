import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { Rocket } from 'lucide-react';
import { apiFetch } from '../api/client';
import { useI18n } from '../i18n';

interface TemplateItem {
  id: string;
  format: string;
  name: string;
  description: string;
  category: string;
  variables?: Array<{ name: string; label: string; default: string; generator?: string }>;
}

interface Props {
  envId: string;
  projectSlug: string;
  onDeployed: (stackId: string) => void;
}

export function TemplatesPage({ envId, projectSlug, onDeployed }: Props) {
  const { t } = useI18n();
  const [selected, setSelected] = useState<TemplateItem | null>(null);
  const [stackName, setStackName] = useState('');
  const [values, setValues] = useState<Record<string, string>>({});

  const tplQ = useQuery({ queryKey: ['templates'], queryFn: () => apiFetch<TemplateItem[]>('/api/v1/templates') });

  function pickTemplate(item: TemplateItem) {
    setSelected(item);
    setStackName(item.id.replace(/[^a-z0-9_-]/g, '-'));
    const init: Record<string, string> = {};
    for (const v of item.variables || []) {
      init[v.name] = v.default;
    }
    setValues(init);
  }

  async function handleDeploy(e: React.FormEvent) {
    e.preventDefault();
    if (!selected) return;
    const st = await apiFetch<{ id: string }>('/api/v1/templates/deploy', {
      method: 'POST',
      body: JSON.stringify({
        template_id: selected.id,
        env_id: envId,
        node_id: 'local-node',
        project_slug: projectSlug || 'default',
        stack_name: stackName,
        values,
      }),
    });
    onDeployed(st.id);
  }

  return (
    <div className="space-y-6">
      <h2 className="text-xl font-bold">{t.templates.title}</h2>

      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3">
        {(tplQ.data || []).map((tpl) => (
          <div key={tpl.id} className="seaport-card flex flex-col justify-between p-4">
            <div>
              <div className="flex items-center justify-between">
                <span className="font-semibold text-slate-100">{tpl.name}</span>
                <span className="rounded bg-slate-800 px-2 py-0.5 text-[10px] text-cyan-300">{tpl.category}</span>
              </div>
              <p className="mt-2 text-xs text-slate-400">{tpl.description}</p>
            </div>
            <button type="button" onClick={() => pickTemplate(tpl)} className="seaport-btn-secondary mt-4 text-xs">
              <Rocket className="h-3.5 w-3.5" /> Configure & Deploy
            </button>
          </div>
        ))}
      </div>

      {selected && (
        <form onSubmit={handleDeploy} className="seaport-card space-y-4 p-5 text-xs">
          <div className="text-sm font-bold">Deploy {selected.name} ({selected.format})</div>
          <div>
            <label className="mb-1 block text-slate-400">Stack Name</label>
            <input className="seaport-input max-w-sm" pattern="^[a-z0-9][a-z0-9_-]{0,62}$" required value={stackName} onChange={(e) => setStackName(e.target.value)} />
          </div>
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            {(selected.variables || []).map((v) => (
              <div key={v.name}>
                <label className="mb-1 block text-slate-400">{v.label} ({v.generator || 'env'})</label>
                <input
                  className="seaport-input font-mono"
                  value={values[v.name] || ''}
                  onChange={(e) => setValues((prev) => ({ ...prev, [v.name]: e.target.value }))}
                />
              </div>
            ))}
          </div>
          <div className="flex gap-2">
            <button type="submit" className="seaport-btn-primary">{t.templates.deploy}</button>
            <button type="button" onClick={() => setSelected(null)} className="seaport-btn-secondary">Cancel</button>
          </div>
        </form>
      )}
    </div>
  );
}
