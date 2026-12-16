import { useEffect, useMemo, useState } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import { FileJson, Plus, Rocket, Search, Trash2, X } from 'lucide-react';
import { apiFetch, type EndpointItem, type NodeItem, type TemplateItem } from '../api/client';
import { useConfirm } from '../components/ConfirmDialog';
import { TableRowsSkeleton } from '../components/Skeleton';
import { useToast } from '../components/ToastProvider';
import { useI18n } from '../i18n';

interface Props {
  orgId?: string;
  envId: string;
  projectSlug: string;
  activeEndpoint?: EndpointItem | null;
  onDeployed: (stackId: string) => void;
}

function toStrictSlug(raw: string): string {
  const s = raw.toLowerCase().replace(/[^a-z0-9_-]+/g, '-').replace(/^[^a-z0-9]+|-+$/g, '').slice(0, 62);
  return s || 'app-stack';
}

export function TemplatesPage({ orgId = '', envId, projectSlug, activeEndpoint = null, onDeployed }: Props) {
  const { t } = useI18n();
  const toast = useToast();
  const confirm = useConfirm();
  const qc = useQueryClient();
  const [searchQuery, setSearchQuery] = useState('');
  const [categoryFilter, setCategoryFilter] = useState('all');
  const [selected, setSelected] = useState<TemplateItem | null>(null);
  const [selectedIsCustom, setSelectedIsCustom] = useState(false);
  const [stackName, setStackName] = useState('');
  const [nodeId, setNodeId] = useState('');
  const [values, setValues] = useState<Record<string, string>>({});
  const [portainerJSON, setPortainerJSON] = useState('');
  const [customTemplates, setCustomTemplates] = useState<TemplateItem[]>([]);
  const [showImport, setShowImport] = useState(false);
  const [showCreateCustom, setShowCreateCustom] = useState(false);
  const [custName, setCustName] = useState('');
  const [custCat, setCustCat] = useState('Custom');
  const [custDesc, setCustDesc] = useState('');
  const [custYAML, setCustYAML] = useState("services:\n  app:\n    image: nginx:${NGINX_TAG:-1.27-alpine}\n    restart: unless-stopped\n");

  const tplQ = useQuery({ queryKey: ['templates'], queryFn: () => apiFetch<TemplateItem[]>('/api/v1/templates') });
  const savedTemplatesQ = useQuery({
    queryKey: ['custom_templates', orgId],
    queryFn: () => apiFetch<TemplateItem[]>(orgId ? `/api/v1/templates/custom?org_id=${encodeURIComponent(orgId)}` : '/api/v1/templates/custom'),
  });
  const nodesQ = useQuery({
    queryKey: ['nodes', orgId],
    queryFn: () => apiFetch<NodeItem[]>(orgId ? `/api/v1/nodes?org_id=${encodeURIComponent(orgId)}` : '/api/v1/nodes'),
  });

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setShowCreateCustom(false);
        setShowImport(false);
        setSelected(null);
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  const categories = useMemo(() => {
    const set = new Set<string>(['all']);
    for (const tpl of [...(tplQ.data || []), ...(savedTemplatesQ.data || []), ...customTemplates]) {
      if (tpl.category) set.add(tpl.category);
    }
    return Array.from(set);
  }, [tplQ.data, savedTemplatesQ.data, customTemplates]);

  const filterTemplate = (tpl: TemplateItem) => {
    if (categoryFilter !== 'all' && (tpl.category || 'Custom') !== categoryFilter) return false;
    const q = searchQuery.trim().toLowerCase();
    if (!q) return true;
    return `${tpl.name} ${tpl.category || ''} ${tpl.description || ''}`.toLowerCase().includes(q);
  };

  function pickTemplate(item: TemplateItem, isCustom = false) {
    setSelected(item);
    setSelectedIsCustom(isCustom);
    setStackName(toStrictSlug(item.name || item.id));
    const init: Record<string, string> = {};
    for (const v of item.variables || []) {
      init[v.name] = v.default || '';
    }
    setValues(init);
  }

  async function parsePortainerCatalog(e: React.FormEvent) {
    e.preventDefault();
    try {
      const parsed = await apiFetch<TemplateItem[]>('/api/v1/templates/parse-portainer', {
        method: 'POST',
        body: JSON.stringify({ json: portainerJSON }),
      });
      setCustomTemplates(parsed || []);
      setShowImport(false);
      toast.success(`Parsed ${(parsed || []).length} templates from Portainer catalog.`);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to parse Portainer v3 templates JSON');
    }
  }

  async function saveCustomTemplate(e: React.FormEvent) {
    e.preventDefault();
    try {
      await apiFetch<TemplateItem>('/api/v1/templates/custom', {
        method: 'POST',
        body: JSON.stringify({
          org_id: orgId,
          name: custName.trim(),
          category: custCat.trim() || 'Custom',
          description: custDesc.trim(),
          compose_yaml: custYAML,
        }),
      });
      setCustName('');
      setCustDesc('');
      setShowCreateCustom(false);
      toast.success('Saved organization app blueprint.');
      void savedTemplatesQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to save custom template');
    }
  }

  async function deleteCustomTemplate(id: string, name: string) {
    const ok = await confirm({
      title: `Delete custom template "${name}"?`,
      description: 'Existing deployed stacks are unaffected, but this blueprint will be removed.',
      confirmLabel: 'Delete Blueprint',
      tone: 'danger',
    });
    if (!ok) return;
    try {
      await apiFetch(`/api/v1/templates/custom/${encodeURIComponent(id)}`, { method: 'DELETE' });
      if (selected?.id === id) {
        setSelected(null);
      }
      toast.success(`Deleted blueprint "${name}".`);
      void savedTemplatesQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to delete custom template');
    }
  }

  async function handleDeploy(e: React.FormEvent) {
    e.preventDefault();
    if (!selected) return;
    const targetNode = nodeId || activeEndpoint?.node_id || nodesQ.data?.[0]?.id || 'local-node';
    try {
      const st = await apiFetch<{ id: string }>('/api/v1/templates/deploy', {
        method: 'POST',
        body: JSON.stringify({
          template_id: selected.id,
          env_id: envId,
          node_id: targetNode,
          project_slug: projectSlug || 'default',
          stack_name: toStrictSlug(stackName),
          values,
          template: selectedIsCustom ? selected : undefined,
        }),
      });
      await qc.invalidateQueries({ queryKey: ['stacks'] });
      toast.success(`Deployed stack "${toStrictSlug(stackName)}" from template.`);
      onDeployed(st.id);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Template deployment failed');
    }
  }

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h2 className="text-xl font-bold">{t.templates.title}</h2>
        <div className="flex flex-wrap items-center gap-2">
          <div className="relative">
            <Search className="pointer-events-none absolute left-2.5 top-2 h-3.5 w-3.5 text-slate-400" />
            <input
              data-seaport-search
              type="text"
              value={searchQuery}
              onChange={(e) => setSearchQuery(e.target.value)}
              placeholder="Search blueprints..."
              className="seaport-input w-52 py-1 pl-8 pr-7 text-xs"
            />
            {searchQuery && (
              <button
                type="button"
                onClick={() => setSearchQuery('')}
                className="absolute right-2 top-1.5 text-slate-400 hover:text-slate-200"
                aria-label="Clear search"
              >
                <X className="h-3.5 w-3.5" />
              </button>
            )}
          </div>
          <button type="button" onClick={() => setShowCreateCustom((v) => !v)} className="seaport-btn-primary text-xs">
            <Plus className="h-3.5 w-3.5" /> New Custom Blueprint
          </button>
          <button type="button" onClick={() => setShowImport((v) => !v)} className="seaport-btn-secondary text-xs">
            <FileJson className="h-3.5 w-3.5 text-cyan-400" /> Import Portainer v3 JSON Catalog
          </button>
        </div>
      </div>

      {categories.length > 1 && (
        <div className="flex flex-wrap gap-1.5 text-xs">
          {categories.map((cat) => (
            <button
              key={cat}
              type="button"
              onClick={() => setCategoryFilter(cat)}
              className={`rounded-lg px-2.5 py-1 font-medium capitalize transition ${
                categoryFilter === cat ? 'bg-cyan-500 text-slate-950 font-semibold' : 'bg-slate-800/80 text-slate-300 hover:bg-slate-800'
              }`}
            >
              {cat}
            </button>
          ))}
        </div>
      )}

      {showCreateCustom && (
        <form onSubmit={saveCustomTemplate} className="seaport-card space-y-3 p-4 text-xs">
          <div className="font-semibold text-slate-200">Save Reusable Organization App Blueprint</div>
          <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
            <input className="seaport-input" placeholder="Blueprint Name (e.g. Internal Wiki)" required value={custName} onChange={(e) => setCustName(e.target.value)} />
            <input className="seaport-input" placeholder="Category (e.g. Internal)" value={custCat} onChange={(e) => setCustCat(e.target.value)} />
            <input className="seaport-input" placeholder="Short description" value={custDesc} onChange={(e) => setCustDesc(e.target.value)} />
          </div>
          <textarea
            className="seaport-input h-36 font-mono"
            required
            value={custYAML}
            onChange={(e) => setCustYAML(e.target.value)}
          />
          <div className="flex gap-2">
            <button type="submit" className="seaport-btn-primary">Save Blueprint</button>
            <button type="button" onClick={() => setShowCreateCustom(false)} className="seaport-btn-secondary">Cancel</button>
          </div>
        </form>
      )}

      {showImport && (
        <form onSubmit={parsePortainerCatalog} className="seaport-card space-y-3 p-4 text-xs">
          <div className="font-semibold text-slate-200">Paste Portainer v3 templates.json payload</div>
          <textarea
            className="seaport-input h-32 font-mono"
            placeholder='{"version":"3","templates":[...]}'
            required
            value={portainerJSON}
            onChange={(e) => setPortainerJSON(e.target.value)}
          />
          <div className="flex gap-2">
            <button type="submit" className="seaport-btn-primary">Parse Catalog</button>
            <button type="button" onClick={() => setShowImport(false)} className="seaport-btn-secondary">Cancel</button>
          </div>
        </form>
      )}

      {(savedTemplatesQ.data || []).length > 0 && (
        <div className="space-y-3">
          <div className="text-xs font-semibold uppercase text-emerald-300">Saved Organization Blueprints ({(savedTemplatesQ.data || []).length})</div>
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3">
            {(savedTemplatesQ.data || []).filter(filterTemplate).map((tpl) => (
              <div key={`saved-${tpl.id}`} className="seaport-card flex flex-col justify-between border-emerald-500/30 p-4">
                <div>
                  <div className="flex items-center justify-between gap-2">
                    <span className="font-semibold text-slate-100">{tpl.name}</span>
                    <div className="flex items-center gap-1.5">
                      <span className="rounded bg-emerald-500/15 px-2 py-0.5 text-[10px] text-emerald-300">{tpl.category || 'Custom'}</span>
                      <button
                        type="button"
                        onClick={() => deleteCustomTemplate(tpl.id, tpl.name)}
                        className="text-rose-400 hover:text-rose-300"
                        title="Delete blueprint"
                      >
                        <Trash2 className="h-3.5 w-3.5" />
                      </button>
                    </div>
                  </div>
                  <p className="mt-2 text-xs text-slate-400">{tpl.description || 'Persistent custom organization blueprint.'}</p>
                </div>
                <button type="button" onClick={() => pickTemplate(tpl, true)} className="seaport-btn-secondary mt-4 text-xs">
                  <Rocket className="h-3.5 w-3.5" /> Configure &amp; Deploy
                </button>
              </div>
            ))}
          </div>
        </div>
      )}

      {customTemplates.length > 0 && (
        <div className="space-y-3">
          <div className="text-xs font-semibold uppercase text-cyan-300">Imported Portainer v3 Templates ({customTemplates.length})</div>
          <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3">
            {customTemplates.filter(filterTemplate).map((tpl) => (
              <div key={`custom-${tpl.id}`} className="seaport-card flex flex-col justify-between border-cyan-500/30 p-4">
                <div>
                  <div className="flex items-center justify-between">
                    <span className="font-semibold text-slate-100">{tpl.name}</span>
                    <span className="rounded bg-cyan-500/15 px-2 py-0.5 text-[10px] text-cyan-300">{tpl.category || 'portainer_v3'}</span>
                  </div>
                  <p className="mt-2 text-xs text-slate-400">{tpl.description}</p>
                </div>
                <button type="button" onClick={() => pickTemplate(tpl, true)} className="seaport-btn-secondary mt-4 text-xs">
                  <Rocket className="h-3.5 w-3.5" /> Configure & Deploy
                </button>
              </div>
            ))}
          </div>
        </div>
      )}

      {tplQ.isLoading ? (
        <TableRowsSkeleton rows={3} cols={3} />
      ) : (
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3">
          {(tplQ.data || []).filter(filterTemplate).map((tpl) => (
            <div key={tpl.id} className="seaport-card flex flex-col justify-between p-4">
              <div>
                <div className="flex items-center justify-between">
                  <span className="font-semibold text-slate-100">{tpl.name}</span>
                  <span className="rounded bg-slate-800 px-2 py-0.5 text-[10px] text-cyan-300">{tpl.category}</span>
                </div>
                <p className="mt-2 text-xs text-slate-400">{tpl.description}</p>
              </div>
              <button type="button" onClick={() => pickTemplate(tpl, false)} className="seaport-btn-secondary mt-4 text-xs">
                <Rocket className="h-3.5 w-3.5" /> Configure & Deploy
              </button>
            </div>
          ))}
        </div>
      )}

      {selected && (
        <form onSubmit={handleDeploy} className="seaport-card space-y-4 p-5 text-xs">
          <div className="text-sm font-bold">Deploy {selected.name} ({selected.format})</div>
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            <div>
              <label className="mb-1 block text-slate-400">Stack Name</label>
              <input className="seaport-input" pattern="^[a-z0-9][a-z0-9_-]{0,62}$" required value={stackName} onChange={(e) => setStackName(e.target.value)} />
            </div>
            <div>
              <label className="mb-1 block text-slate-400">Target Node</label>
              <select
                className="seaport-input"
                value={nodeId || activeEndpoint?.node_id || nodesQ.data?.[0]?.id || 'local-node'}
                onChange={(e) => setNodeId(e.target.value)}
              >
                {(nodesQ.data || []).map((n) => (
                  <option key={n.id} value={n.id}>{n.name} ({n.status})</option>
                ))}
                {(nodesQ.data || []).length === 0 && <option value="local-node">local-node</option>}
              </select>
            </div>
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
