import { useMemo, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import {
  Activity,
  ArrowDownUp,
  Box,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Cloud,
  Copy,
  Edit3,
  FolderKanban,
  Globe,
  KeyRound,
  Layers,
  Link2,
  Network,
  Plus,
  RefreshCw,
  Search,
  Server,
  Shield,
  Tag,
  Trash2,
  Users,
  X,
} from 'lucide-react';
import {
  apiFetch,
  type EndpointAccessItem,
  type EndpointGroupItem,
  type EndpointItem,
  type EndpointTagItem,
  type WizardCommands,
} from '../api/client';
import { useI18n } from '../i18n';

interface Props {
  orgId: string;
  activeEndpointId: string;
  onSelectEndpoint: (ep: EndpointItem | null) => void;
  onOpenResources: (ep: EndpointItem) => void;
}

type SubTab = 'environments' | 'wizard' | 'groups' | 'tags';
type PlatformKind = 'docker_standalone' | 'docker_swarm' | 'podman' | 'kubernetes' | 'aci' | 'portainer_sync';
type ConnectMethod = 'seaport_agent' | 'portainer_agent' | 'docker_api' | 'socket' | 'edge_agent' | 'kubernetes_api';
type SortField = 'name' | 'type' | 'url' | 'group_name' | 'status';

interface UserSummary {
  id: string;
  email: string;
  display_name: string;
  is_superadmin: boolean;
}

interface PortainerConn {
  id: string;
  name: string;
  base_url: string;
  status: string;
}

function envTypeLabel(envType: string): string {
  switch (envType) {
    case 'docker_standalone':
      return 'Docker';
    case 'docker_swarm':
      return 'Docker Swarm';
    case 'podman':
      return 'Podman';
    case 'kubernetes':
      return 'Kubernetes';
    case 'aci':
      return 'ACI';
    default:
      return envType;
  }
}

export function EndpointsPage({ orgId, activeEndpointId, onSelectEndpoint, onOpenResources }: Props) {
  const { t } = useI18n();
  const [subTab, setSubTab] = useState<SubTab>('environments');

  // Table filter & sort state
  const [search, setSearch] = useState('');
  const [groupFilter, setGroupFilter] = useState('');
  const [sourceFilter, setSourceFilter] = useState<'all' | 'native' | 'portainer'>('all');
  const [sortBy, setSortBy] = useState<SortField>('name');
  const [sortDir, setSortDir] = useState<'asc' | 'desc'>('asc');
  const [pageSize, setPageSize] = useState<number>(25);
  const [pageIdx, setPageIdx] = useState<number>(0);
  const [selectedIds, setSelectedIds] = useState<string[]>([]);
  const [deleteOnPortainer, setDeleteOnPortainer] = useState(false);

  // Feedback & inspector
  const [banner, setBanner] = useState<{ kind: 'ok' | 'err'; text: string } | null>(null);
  const [inspectedEndpoint, setInspectedEndpoint] = useState<EndpointItem | null>(null);
  const [pingingId, setPingingId] = useState('');
  const [syncing, setSyncing] = useState(false);

  // Modals: Edit & Manage Access
  const [editingEp, setEditingEp] = useState<EndpointItem | null>(null);
  const [editName, setEditName] = useState('');
  const [editURL, setEditURL] = useState('');
  const [editPublicURL, setEditPublicURL] = useState('');
  const [editGroupId, setEditGroupId] = useState('');
  const [editTags, setEditTags] = useState<string[]>([]);
  const [editSyncPortainer, setEditSyncPortainer] = useState(true);

  const [accessEp, setAccessEp] = useState<EndpointItem | null>(null);
  const [accessDraft, setAccessDraft] = useState<Array<{ user_id: string; role: string }>>([]);

  // Quick Setup Wizard state (Step 1 + Step 2)
  const [wizStep, setWizStep] = useState<1 | 2>(1);
  const [wizPlatform, setWizPlatform] = useState<PlatformKind>('docker_standalone');
  const [wizMethod, setWizMethod] = useState<ConnectMethod>('seaport_agent');
  const [wizOS, setWizOS] = useState<'linux_wsl' | 'windows_wcs'>('linux_wsl');
  const [wizName, setWizName] = useState('');
  const [wizAddress, setWizAddress] = useState('');
  const [wizPublicURL, setWizPublicURL] = useState('');
  const [wizGroupId, setWizGroupId] = useState('');
  const [wizTags, setWizTags] = useState<string[]>([]);
  const [wizTLS, setWizTLS] = useState(false);
  const [wizTLSSkip, setWizTLSSkip] = useState(false);
  const [wizCA, setWizCA] = useState('');
  const [wizCert, setWizCert] = useState('');
  const [wizKey, setWizKey] = useState('');
  const [wizMoreOpen, setWizMoreOpen] = useState(false);
  const [wizPortainerRegConnId, setWizPortainerRegConnId] = useState('');
  const [wizCopied, setWizCopied] = useState(false);
  const [wizCreatedList, setWizCreatedList] = useState<Array<{ ep: EndpointItem; commands: WizardCommands }>>([]);

  // Portainer link inline inside Wizard
  const [pName, setPName] = useState('Portainer Server');
  const [pURL, setPURL] = useState('');
  const [pKey, setPKey] = useState('');
  const [pInsecure, setPInsecure] = useState(true);
  const [pConnId, setPConnId] = useState('');

  // Groups & Tags forms
  const [newGroupName, setNewGroupName] = useState('');
  const [newGroupDesc, setNewGroupDesc] = useState('');
  const [newTagName, setNewTagName] = useState('');

  // Queries
  const endpointsQ = useQuery({
    queryKey: ['endpoints', orgId, search, groupFilter, sourceFilter, sortBy, sortDir],
    queryFn: () => {
      const qs = new URLSearchParams({
        org_id: orgId,
        search,
        group_id: groupFilter,
        source: sourceFilter === 'all' ? '' : sourceFilter,
        sort_by: sortBy,
        sort_dir: sortDir,
      });
      return apiFetch<EndpointItem[]>(`/api/v1/endpoints?${qs.toString()}`);
    },
    enabled: !!orgId,
  });

  const groupsQ = useQuery({
    queryKey: ['endpoint_groups', orgId],
    queryFn: () => apiFetch<EndpointGroupItem[]>(`/api/v1/endpoint-groups?org_id=${orgId}`),
    enabled: !!orgId,
  });

  const tagsQ = useQuery({
    queryKey: ['endpoint_tags', orgId],
    queryFn: () => apiFetch<EndpointTagItem[]>(`/api/v1/endpoint-tags?org_id=${orgId}`),
    enabled: !!orgId,
  });

  const portainerQ = useQuery({
    queryKey: ['portainer_conns', orgId],
    queryFn: () => apiFetch<PortainerConn[]>(`/api/v1/portainer/connections?org_id=${orgId}`),
    enabled: !!orgId,
  });

  const usersQ = useQuery({
    queryKey: ['users'],
    queryFn: () => apiFetch<UserSummary[]>('/api/v1/users'),
    enabled: !!accessEp,
  });

  const wizCmdQ = useQuery({
    queryKey: ['wizard_cmds', wizPlatform, wizMethod, wizName, wizAddress],
    queryFn: () => {
      const qs = new URLSearchParams({
        env_type: wizPlatform === 'portainer_sync' ? 'docker_standalone' : wizPlatform,
        connect_mode: wizMethod,
        name: wizName,
        url: wizAddress,
      });
      return apiFetch<WizardCommands>(`/api/v1/endpoints/wizard-commands?${qs.toString()}`);
    },
    enabled: subTab === 'wizard' && wizStep === 2 && wizPlatform !== 'portainer_sync',
  });

  const allEndpoints = endpointsQ.data || [];
  const paginatedEndpoints = useMemo(() => {
    if (pageSize <= 0) return allEndpoints;
    const start = pageIdx * pageSize;
    return allEndpoints.slice(start, start + pageSize);
  }, [allEndpoints, pageIdx, pageSize]);

  const anySelectedFromPortainer = useMemo(
    () => allEndpoints.some((e) => selectedIds.includes(e.id) && !!e.portainer_conn_id),
    [allEndpoints, selectedIds]
  );

  function toggleSort(field: SortField) {
    if (sortBy === field) {
      setSortDir((d) => (d === 'asc' ? 'desc' : 'asc'));
    } else {
      setSortBy(field);
      setSortDir('asc');
    }
  }

  function toggleSelect(id: string) {
    setSelectedIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]));
  }

  function toggleSelectAll() {
    if (paginatedEndpoints.length === 0) return;
    const visibleIds = paginatedEndpoints.map((e) => e.id);
    const allChecked = visibleIds.every((id) => selectedIds.includes(id));
    if (allChecked) {
      setSelectedIds((prev) => prev.filter((id) => !visibleIds.includes(id)));
    } else {
      setSelectedIds((prev) => Array.from(new Set([...prev, ...visibleIds])));
    }
  }

  async function handleBulkRemove() {
    if (selectedIds.length === 0) return;
    try {
      const res = await apiFetch<{ deleted: number }>('/api/v1/endpoints/bulk-delete', {
        method: 'POST',
        body: JSON.stringify({
          org_id: orgId,
          ids: selectedIds,
          delete_on_portainer: deleteOnPortainer,
        }),
      });
      if (selectedIds.includes(activeEndpointId)) {
        onSelectEndpoint(null);
      }
      if (inspectedEndpoint && selectedIds.includes(inspectedEndpoint.id)) {
        setInspectedEndpoint(null);
      }
      setSelectedIds([]);
      setDeleteOnPortainer(false);
      setBanner({ kind: 'ok', text: `Removed ${res.deleted} environment(s).` });
      void endpointsQ.refetch();
      void groupsQ.refetch();
      void tagsQ.refetch();
    } catch (err) {
      setBanner({ kind: 'err', text: String(err) });
    }
  }

  async function handlePing(ep: EndpointItem) {
    setPingingId(ep.id);
    try {
      const refreshed = await apiFetch<EndpointItem>(`/api/v1/endpoints/${ep.id}/ping`, { method: 'POST' });
      if (inspectedEndpoint?.id === ep.id) {
        setInspectedEndpoint(refreshed);
      }
      if (activeEndpointId === ep.id) {
        onSelectEndpoint(refreshed);
      }
      setBanner({ kind: 'ok', text: `Checked "${refreshed.name}": status=${refreshed.status}` });
      void endpointsQ.refetch();
    } catch (err) {
      setBanner({ kind: 'err', text: String(err) });
    } finally {
      setPingingId('');
    }
  }

  async function handleSyncPortainer(connId = '') {
    setSyncing(true);
    try {
      const sum = await apiFetch<{ connections_scanned: number; groups_synced: number; tags_synced: number; endpoints_synced: number; errors?: string[] }>(
        '/api/v1/endpoints/sync-portainer',
        {
          method: 'POST',
          body: JSON.stringify({ org_id: orgId, connection_id: connId }),
        }
      );
      if (sum.connections_scanned === 0) {
        setBanner({ kind: 'err', text: 'No Portainer.io server linked yet. Link one via Quick Setup Wizard -> Portainer.io Sync or Portainer Bridge.' });
      } else if (sum.errors && sum.errors.length > 0) {
        setBanner({
          kind: 'err',
          text: `Synced ${sum.endpoints_synced} environments (${sum.groups_synced} groups, ${sum.tags_synced} tags) with warnings: ${sum.errors.join('; ')}`,
        });
      } else {
        setBanner({
          kind: 'ok',
          text: `Synced ${sum.endpoints_synced} environments, ${sum.groups_synced} groups, and ${sum.tags_synced} tags from Portainer.io.`,
        });
      }
      void endpointsQ.refetch();
      void groupsQ.refetch();
      void tagsQ.refetch();
    } catch (err) {
      setBanner({ kind: 'err', text: String(err) });
    } finally {
      setSyncing(false);
    }
  }

  function openEditModal(ep: EndpointItem) {
    setEditingEp(ep);
    setEditName(ep.name);
    setEditURL(ep.url);
    setEditPublicURL(ep.public_url || '');
    setEditGroupId(ep.group_id);
    setEditTags(ep.tags || []);
    setEditSyncPortainer(true);
  }

  async function saveEditModal(e: React.FormEvent) {
    e.preventDefault();
    if (!editingEp) return;
    try {
      const updated = await apiFetch<EndpointItem>(`/api/v1/endpoints/${editingEp.id}`, {
        method: 'PUT',
        body: JSON.stringify({
          name: editName,
          url: editURL,
          public_url: editPublicURL,
          group_id: editGroupId,
          tags: editTags,
          sync_to_portainer: editSyncPortainer,
        }),
      });
      if (inspectedEndpoint?.id === updated.id) setInspectedEndpoint(updated);
      if (activeEndpointId === updated.id) onSelectEndpoint(updated);
      setEditingEp(null);
      setBanner({ kind: 'ok', text: `Updated environment "${updated.name}".` });
      void endpointsQ.refetch();
      void groupsQ.refetch();
      void tagsQ.refetch();
    } catch (err) {
      setBanner({ kind: 'err', text: String(err) });
    }
  }

  async function openManageAccess(ep: EndpointItem) {
    setAccessEp(ep);
    try {
      const cur = await apiFetch<EndpointAccessItem[]>(`/api/v1/endpoints/${ep.id}/access`);
      setAccessDraft(cur.map((c) => ({ user_id: c.user_id, role: c.role })));
    } catch (err) {
      setBanner({ kind: 'err', text: String(err) });
      setAccessEp(null);
    }
  }

  async function saveManageAccess() {
    if (!accessEp) return;
    try {
      await apiFetch<EndpointAccessItem[]>(`/api/v1/endpoints/${accessEp.id}/access`, {
        method: 'PUT',
        body: JSON.stringify({ policies: accessDraft }),
      });
      setAccessEp(null);
      setBanner({ kind: 'ok', text: `Access policies updated for "${accessEp.name}".` });
      void endpointsQ.refetch();
    } catch (err) {
      setBanner({ kind: 'err', text: String(err) });
    }
  }

  function startWizard() {
    if (wizPlatform === 'kubernetes') {
      setWizMethod('portainer_agent');
    } else if (wizPlatform === 'podman' || wizPlatform === 'aci') {
      setWizMethod('docker_api');
    } else {
      setWizMethod('seaport_agent');
    }
    setWizStep(2);
  }

  async function handleWizardConnect(e: React.FormEvent) {
    e.preventDefault();
    try {
      const res = await apiFetch<{ endpoint: EndpointItem; commands: WizardCommands }>('/api/v1/endpoints', {
        method: 'POST',
        body: JSON.stringify({
          org_id: orgId,
          name: wizName,
          env_type: wizPlatform === 'portainer_sync' ? 'docker_standalone' : wizPlatform,
          connect_mode: wizMethod,
          url: wizAddress,
          public_url: wizPublicURL,
          group_id: wizGroupId,
          tags: wizTags,
          tls_enabled: wizTLS,
          tls_skip_verify: wizTLSSkip,
          tls_ca_pem: wizCA,
          tls_cert_pem: wizCert,
          tls_key_pem: wizKey,
          register_on_portainer_conn_id: wizPortainerRegConnId,
        }),
      });
      setWizCreatedList((prev) => [{ ep: res.endpoint, commands: res.commands }, ...prev]);
      setWizName('');
      setWizAddress('');
      setWizPublicURL('');
      setBanner({ kind: 'ok', text: `Environment "${res.endpoint.name}" registered (${res.endpoint.status}).` });
      void endpointsQ.refetch();
      void groupsQ.refetch();
      void tagsQ.refetch();
    } catch (err) {
      setBanner({ kind: 'err', text: String(err) });
    }
  }

  async function handleWizardLinkPortainer(e: React.FormEvent) {
    e.preventDefault();
    try {
      const conn = await apiFetch<PortainerConn>('/api/v1/portainer/connections', {
        method: 'POST',
        body: JSON.stringify({
          org_id: orgId,
          name: pName,
          base_url: pURL,
          api_key: pKey,
          allow_insecure_tls: pInsecure,
        }),
      });
      setPKey('');
      setPConnId(conn.id);
      await portainerQ.refetch();
      await handleSyncPortainer(conn.id);
    } catch (err) {
      setBanner({ kind: 'err', text: String(err) });
    }
  }

  async function createGroup(e: React.FormEvent) {
    e.preventDefault();
    try {
      await apiFetch('/api/v1/endpoint-groups', {
        method: 'POST',
        body: JSON.stringify({ org_id: orgId, name: newGroupName, description: newGroupDesc }),
      });
      setNewGroupName('');
      setNewGroupDesc('');
      void groupsQ.refetch();
    } catch (err) {
      setBanner({ kind: 'err', text: String(err) });
    }
  }

  async function createTag(e: React.FormEvent) {
    e.preventDefault();
    try {
      await apiFetch('/api/v1/endpoint-tags', {
        method: 'POST',
        body: JSON.stringify({ org_id: orgId, name: newTagName }),
      });
      setNewTagName('');
      void tagsQ.refetch();
    } catch (err) {
      setBanner({ kind: 'err', text: String(err) });
    }
  }

  function copyText(txt: string) {
    void navigator.clipboard.writeText(txt);
    setWizCopied(true);
    setTimeout(() => setWizCopied(false), 1800);
  }

  const commandText = wizCmdQ.data ? wizCmdQ.data[wizOS] : '';

  return (
    <div className="space-y-5">
      {/* Header + Environment-related Sub-navigation */}
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h2 className="flex items-center gap-2 text-xl font-bold text-slate-100">
            <Globe className="h-5 w-5 text-cyan-400" />
            {t.endpoints.title}
          </h2>
          <p className="text-xs text-slate-400">{t.endpoints.subtitle}</p>
        </div>

        <div className="flex flex-wrap items-center gap-1.5 rounded-xl border border-slate-800 bg-slate-900/70 p-1 text-xs">
          {(
            [
              { key: 'environments', label: t.endpoints.tabs.environments, icon: <Server className="h-3.5 w-3.5" /> },
              { key: 'wizard', label: t.endpoints.tabs.wizard, icon: <Plus className="h-3.5 w-3.5" /> },
              { key: 'groups', label: t.endpoints.tabs.groups, icon: <FolderKanban className="h-3.5 w-3.5" /> },
              { key: 'tags', label: t.endpoints.tabs.tags, icon: <Tag className="h-3.5 w-3.5" /> },
            ] as const
          ).map((item) => (
            <button
              key={item.key}
              type="button"
              onClick={() => {
                setSubTab(item.key);
                if (item.key === 'wizard') setWizStep(1);
              }}
              className={`flex items-center gap-1.5 rounded-lg px-3 py-1.5 font-semibold transition ${
                subTab === item.key ? 'bg-cyan-500 text-slate-950' : 'text-slate-300 hover:bg-slate-800'
              }`}
            >
              {item.icon}
              {item.label}
            </button>
          ))}
        </div>
      </div>

      {banner && (
        <div
          className={`flex items-center justify-between rounded-lg border px-4 py-2.5 text-xs ${
            banner.kind === 'ok'
              ? 'border-emerald-500/30 bg-emerald-500/10 text-emerald-200'
              : 'border-rose-500/30 bg-rose-500/10 text-rose-200'
          }`}
        >
          <span>{banner.text}</span>
          <button type="button" onClick={() => setBanner(null)} className="text-slate-400 hover:text-slate-200">
            <X className="h-3.5 w-3.5" />
          </button>
        </div>
      )}

      {/* ==================== TAB 1: ENVIRONMENTS (/endpoints) ==================== */}
      {subTab === 'environments' && (
        <div className="space-y-4">
          <div className="seaport-card space-y-3 p-4">
            {/* Top Toolbar */}
            <div className="flex flex-wrap items-center justify-between gap-3">
              <div className="flex flex-wrap items-center gap-2 text-xs">
                <span className="font-semibold text-slate-200">Environments ({allEndpoints.length})</span>
                <div className="flex items-center gap-1 rounded-lg border border-slate-800 bg-slate-950 p-0.5">
                  {(
                    [
                      { k: 'all', label: 'All Sources' },
                      { k: 'native', label: 'Compose Seaport' },
                      { k: 'portainer', label: 'Portainer.io' },
                    ] as const
                  ).map((s) => (
                    <button
                      key={s.k}
                      type="button"
                      onClick={() => {
                        setSourceFilter(s.k);
                        setPageIdx(0);
                      }}
                      className={`rounded px-2.5 py-1 ${sourceFilter === s.k ? 'bg-slate-800 text-cyan-300' : 'text-slate-400 hover:text-slate-200'}`}
                    >
                      {s.label}
                    </button>
                  ))}
                </div>
              </div>

              <div className="flex flex-wrap items-center gap-2">
                <div className="relative">
                  <Search className="pointer-events-none absolute left-2.5 top-2 h-3.5 w-3.5 text-slate-500" />
                  <input
                    className="seaport-input w-56 py-1.5 pl-8 text-xs"
                    placeholder={t.endpoints.searchPlaceholder}
                    value={search}
                    onChange={(e) => {
                      setSearch(e.target.value);
                      setPageIdx(0);
                    }}
                  />
                </div>

                <button
                  type="button"
                  disabled={syncing}
                  onClick={() => handleSyncPortainer('')}
                  className="seaport-btn-secondary py-1.5 text-xs"
                >
                  <RefreshCw className={`h-3.5 w-3.5 ${syncing ? 'animate-spin' : ''}`} />
                  {t.endpoints.syncPortainer}
                </button>

                <button
                  type="button"
                  disabled={selectedIds.length === 0}
                  onClick={handleBulkRemove}
                  className={`flex items-center gap-1.5 rounded-lg px-3 py-1.5 text-xs font-semibold transition ${
                    selectedIds.length > 0
                      ? 'bg-rose-600 text-white hover:bg-rose-500'
                      : 'cursor-not-allowed bg-slate-800 text-slate-500'
                  }`}
                >
                  <Trash2 className="h-3.5 w-3.5" />
                  {t.endpoints.remove}
                </button>

                <button
                  type="button"
                  onClick={() => {
                    setSubTab('wizard');
                    setWizStep(1);
                  }}
                  className="seaport-btn-primary py-1.5 text-xs"
                >
                  <Plus className="h-3.5 w-3.5" />
                  {t.endpoints.addEnvironment}
                </button>
              </div>
            </div>

            {/* Optional Portainer remote delete warning + Group filter pills */}
            <div className="flex flex-wrap items-center justify-between gap-2 text-xs">
              <div className="flex flex-wrap items-center gap-1.5">
                <button
                  type="button"
                  onClick={() => {
                    setGroupFilter('');
                    setPageIdx(0);
                  }}
                  className={`rounded-full px-2.5 py-0.5 border ${
                    groupFilter === ''
                      ? 'border-cyan-500/60 bg-cyan-500/15 text-cyan-200'
                      : 'border-slate-800 bg-slate-950 text-slate-400'
                  }`}
                >
                  All Groups
                </button>
                {(groupsQ.data || []).map((g) => (
                  <button
                    key={g.id}
                    type="button"
                    onClick={() => {
                      setGroupFilter(g.id);
                      setPageIdx(0);
                    }}
                    className={`rounded-full px-2.5 py-0.5 border ${
                      groupFilter === g.id
                        ? 'border-cyan-500/60 bg-cyan-500/15 text-cyan-200'
                        : 'border-slate-800 bg-slate-950 text-slate-400'
                    }`}
                  >
                    {g.name} ({g.endpoint_count})
                  </button>
                ))}
              </div>

              {anySelectedFromPortainer && (
                <label className="flex items-center gap-2 rounded border border-rose-500/30 bg-rose-500/10 px-2.5 py-1 text-rose-200">
                  <input
                    type="checkbox"
                    checked={deleteOnPortainer}
                    onChange={(e) => setDeleteOnPortainer(e.target.checked)}
                  />
                  Also delete selected environments on remote Portainer.io server
                </label>
              )}
            </div>

            {/* Environments Table */}
            <div className="overflow-x-auto">
              <table className="w-full text-left text-xs">
                <thead className="border-y border-slate-800 bg-slate-950/60 text-slate-400">
                  <tr>
                    <th className="w-8 px-2 py-2.5">
                      <input
                        type="checkbox"
                        checked={
                          paginatedEndpoints.length > 0 &&
                          paginatedEndpoints.every((e) => selectedIds.includes(e.id))
                        }
                        onChange={toggleSelectAll}
                      />
                    </th>
                    <th className="py-2.5">
                      <button type="button" onClick={() => toggleSort('name')} className="flex items-center gap-1 hover:text-slate-200">
                        Name <ArrowDownUp className="h-3 w-3" />
                      </button>
                    </th>
                    <th>
                      <button type="button" onClick={() => toggleSort('type')} className="flex items-center gap-1 hover:text-slate-200">
                        Type <ArrowDownUp className="h-3 w-3" />
                      </button>
                    </th>
                    <th>
                      <button type="button" onClick={() => toggleSort('url')} className="flex items-center gap-1 hover:text-slate-200">
                        URL <ArrowDownUp className="h-3 w-3" />
                      </button>
                    </th>
                    <th>
                      <button type="button" onClick={() => toggleSort('group_name')} className="flex items-center gap-1 hover:text-slate-200">
                        Group Name <ArrowDownUp className="h-3 w-3" />
                      </button>
                    </th>
                    <th>
                      <button type="button" onClick={() => toggleSort('status')} className="flex items-center gap-1 hover:text-slate-200">
                        Status <ArrowDownUp className="h-3 w-3" />
                      </button>
                    </th>
                    <th className="text-right">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  {paginatedEndpoints.map((ep) => {
                    const isActive = activeEndpointId === ep.id;
                    return (
                      <tr
                        key={ep.id}
                        className={`border-b border-slate-900 transition hover:bg-slate-900/50 ${
                          isActive ? 'bg-cyan-500/5' : ''
                        }`}
                      >
                        <td className="px-2 py-2.5">
                          <input
                            type="checkbox"
                            checked={selectedIds.includes(ep.id)}
                            onChange={() => toggleSelect(ep.id)}
                          />
                        </td>
                        <td className="py-2.5">
                          <button
                            type="button"
                            onClick={() => {
                              onSelectEndpoint(ep);
                              setInspectedEndpoint(ep);
                            }}
                            className="flex items-center gap-2 font-semibold text-cyan-300 hover:underline"
                          >
                            <span>{ep.name}</span>
                            {isActive && (
                              <span className="rounded bg-cyan-500/20 px-1.5 py-0.5 text-[10px] text-cyan-200">
                                Active
                              </span>
                            )}
                            {ep.restricted && (
                              <span title="Explicit Manage Access rules active">
                                <Shield className="h-3 w-3 text-amber-400" />
                              </span>
                            )}
                          </button>
                          {ep.tags && ep.tags.length > 0 && (
                            <div className="mt-1 flex flex-wrap gap-1">
                              {ep.tags.map((tg) => (
                                <span
                                  key={tg}
                                  className="rounded border border-slate-800 bg-slate-950 px-1.5 py-0.2 text-[10px] text-slate-400"
                                >
                                  #{tg}
                                </span>
                              ))}
                            </div>
                          )}
                        </td>
                        <td>
                          <div className="flex flex-wrap items-center gap-1.5">
                            <span className="flex items-center gap-1 text-slate-200">
                              {ep.env_type === 'kubernetes' ? (
                                <Network className="h-3.5 w-3.5 text-sky-400" />
                              ) : ep.env_type === 'aci' ? (
                                <Cloud className="h-3.5 w-3.5 text-indigo-400" />
                              ) : (
                                <Box className="h-3.5 w-3.5 text-cyan-400" />
                              )}
                              {envTypeLabel(ep.env_type)}
                            </span>
                            {ep.portainer_conn_id ? (
                              <span className="rounded bg-indigo-500/15 px-1.5 py-0.5 text-[10px] text-indigo-300">
                                Portainer{ep.portainer_conn_name ? `: ${ep.portainer_conn_name}` : '.io'}
                              </span>
                            ) : (
                              <span className="rounded bg-slate-800 px-1.5 py-0.5 text-[10px] text-slate-400">
                                {ep.connect_mode}
                              </span>
                            )}
                          </div>
                        </td>
                        <td className="font-mono text-slate-300">{ep.url}</td>
                        <td>
                          <span className="rounded bg-slate-800/80 px-2 py-0.5 text-slate-200">
                            {ep.group_name || 'Unassigned'}
                          </span>
                        </td>
                        <td>
                          <div className="flex items-center gap-1.5">
                            <span
                              className={`rounded-full px-2 py-0.5 text-[10px] font-semibold ${
                                ep.status === 'online'
                                  ? 'bg-emerald-500/15 text-emerald-300'
                                  : ep.status === 'pending'
                                  ? 'bg-amber-500/15 text-amber-300'
                                  : 'bg-rose-500/15 text-rose-300'
                              }`}
                            >
                              {ep.status}
                            </span>
                            <button
                              type="button"
                              title="Ping & refresh snapshot"
                              onClick={() => handlePing(ep)}
                              className="text-slate-400 hover:text-cyan-300"
                            >
                              <Activity className={`h-3.5 w-3.5 ${pingingId === ep.id ? 'animate-pulse text-cyan-400' : ''}`} />
                            </button>
                          </div>
                        </td>
                        <td className="text-right">
                          <div className="flex justify-end gap-2">
                            <button
                              type="button"
                              onClick={() => openManageAccess(ep)}
                              className="flex items-center gap-1 text-sky-400 hover:text-sky-300"
                            >
                              <Users className="h-3.5 w-3.5" />
                              {t.endpoints.manageAccess}
                            </button>
                            <button
                              type="button"
                              onClick={() => openEditModal(ep)}
                              className="text-slate-400 hover:text-slate-200"
                              title="Edit Environment"
                            >
                              <Edit3 className="h-3.5 w-3.5" />
                            </button>
                            <button
                              type="button"
                              onClick={() => {
                                onSelectEndpoint(ep);
                                onOpenResources(ep);
                              }}
                              className="rounded border border-slate-700 px-2 py-0.5 text-[11px] text-slate-200 hover:border-cyan-500 hover:text-cyan-300"
                            >
                              Resources
                            </button>
                          </div>
                        </td>
                      </tr>
                    );
                  })}
                  {paginatedEndpoints.length === 0 && (
                    <tr>
                      <td colSpan={7} className="py-8 text-center text-slate-500">
                        No environments match your filter. Click "+ {t.endpoints.addEnvironment}" or "{t.endpoints.syncPortainer}".
                      </td>
                    </tr>
                  )}
                </tbody>
              </table>
            </div>

            {/* Pagination Footer */}
            <div className="flex flex-wrap items-center justify-between gap-2 text-xs text-slate-400">
              <div>
                Showing {paginatedEndpoints.length} of {allEndpoints.length} environment(s)
              </div>
              <div className="flex items-center gap-3">
                <label className="flex items-center gap-1.5">
                  Items per page
                  <select
                    className="seaport-input w-auto py-1 text-xs"
                    value={pageSize}
                    onChange={(e) => {
                      setPageSize(Number(e.target.value));
                      setPageIdx(0);
                    }}
                  >
                    <option value={10}>10</option>
                    <option value={25}>25</option>
                    <option value={50}>50</option>
                    <option value={0}>All</option>
                  </select>
                </label>
                {pageSize > 0 && allEndpoints.length > pageSize && (
                  <div className="flex items-center gap-1">
                    <button
                      type="button"
                      disabled={pageIdx === 0}
                      onClick={() => setPageIdx((p) => Math.max(0, p - 1))}
                      className="seaport-btn-secondary px-2 py-1"
                    >
                      Prev
                    </button>
                    <span>Page {pageIdx + 1}</span>
                    <button
                      type="button"
                      disabled={(pageIdx + 1) * pageSize >= allEndpoints.length}
                      onClick={() => setPageIdx((p) => p + 1)}
                      className="seaport-btn-secondary px-2 py-1"
                    >
                      Next
                    </button>
                  </div>
                )}
              </div>
            </div>
          </div>

          {/* Active Environment Inspector Card */}
          {inspectedEndpoint && (
            <div className="seaport-card space-y-3 border-cyan-500/30 p-4 text-xs">
              <div className="flex flex-wrap items-center justify-between gap-2">
                <div className="flex items-center gap-2">
                  <Server className="h-4 w-4 text-cyan-400" />
                  <span className="text-sm font-bold text-slate-100">{inspectedEndpoint.name}</span>
                  <span className="font-mono text-slate-400">({inspectedEndpoint.url})</span>
                </div>
                <div className="flex items-center gap-2">
                  <button
                    type="button"
                    onClick={() => handlePing(inspectedEndpoint)}
                    className="seaport-btn-secondary px-2.5 py-1"
                  >
                    <Activity className="h-3.5 w-3.5" /> Ping
                  </button>
                  <button
                    type="button"
                    onClick={() => {
                      onSelectEndpoint(inspectedEndpoint);
                      onOpenResources(inspectedEndpoint);
                    }}
                    className="seaport-btn-primary px-3 py-1"
                  >
                    Open {inspectedEndpoint.env_type === 'kubernetes' ? 'Kubernetes' : 'Docker'} Resources
                  </button>
                  <button
                    type="button"
                    onClick={() => setInspectedEndpoint(null)}
                    className="text-slate-400 hover:text-slate-200"
                  >
                    <X className="h-4 w-4" />
                  </button>
                </div>
              </div>
              <div className="grid grid-cols-2 gap-3 sm:grid-cols-6">
                <div className="rounded border border-slate-800 bg-slate-950 p-2.5">
                  <div className="text-slate-500">Status</div>
                  <div className="mt-0.5 font-semibold text-emerald-300">{inspectedEndpoint.status}</div>
                </div>
                <div className="rounded border border-slate-800 bg-slate-950 p-2.5">
                  <div className="text-slate-500">Running / Stopped</div>
                  <div className="mt-0.5 font-semibold text-slate-100">
                    {inspectedEndpoint.snapshot.running_containers} / {inspectedEndpoint.snapshot.stopped_containers}
                  </div>
                </div>
                <div className="rounded border border-slate-800 bg-slate-950 p-2.5">
                  <div className="text-slate-500">Stacks</div>
                  <div className="mt-0.5 font-semibold text-slate-100">{inspectedEndpoint.snapshot.stack_count}</div>
                </div>
                <div className="rounded border border-slate-800 bg-slate-950 p-2.5">
                  <div className="text-slate-500">Images / Volumes</div>
                  <div className="mt-0.5 font-semibold text-slate-100">
                    {inspectedEndpoint.snapshot.image_count} / {inspectedEndpoint.snapshot.volume_count}
                  </div>
                </div>
                <div className="rounded border border-slate-800 bg-slate-950 p-2.5">
                  <div className="text-slate-500">CPU / RAM</div>
                  <div className="mt-0.5 font-semibold text-slate-100">
                    {inspectedEndpoint.snapshot.cpu_cores || '-'} CPU /{' '}
                    {inspectedEndpoint.snapshot.memory_bytes
                      ? `${(inspectedEndpoint.snapshot.memory_bytes / (1024 ** 3)).toFixed(1)} GB`
                      : '-'}
                  </div>
                </div>
                <div className="rounded border border-slate-800 bg-slate-950 p-2.5">
                  <div className="text-slate-500">Engine Version</div>
                  <div className="mt-0.5 font-mono text-slate-200">{inspectedEndpoint.snapshot.version || '-'}</div>
                </div>
              </div>
            </div>
          )}
        </div>
      )}

      {/* ==================== TAB 2: QUICK SETUP WIZARD ==================== */}
      {subTab === 'wizard' && (
        <div className="space-y-4">
          {wizStep === 1 ? (
            <div className="seaport-card space-y-5 p-6">
              <div>
                <h3 className="text-base font-bold text-slate-100">{t.endpoints.wizardStep1Title}</h3>
                <p className="mt-1 text-xs text-slate-400">{t.endpoints.wizardSelectSubtitle}</p>
              </div>

              <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3">
                {(
                  [
                    {
                      key: 'docker_standalone',
                      title: 'Docker Standalone',
                      desc: 'Connect to Docker Standalone via Outbound mTLS Agent, Portainer Agent (:9001), API or Socket',
                      icon: <Box className="h-7 w-7 text-cyan-400" />,
                    },
                    {
                      key: 'docker_swarm',
                      title: 'Docker Swarm',
                      desc: 'Connect to Docker Swarm cluster manager via URL/IP, Agent or Socket',
                      icon: <Layers className="h-7 w-7 text-sky-400" />,
                    },
                    {
                      key: 'podman',
                      title: 'Podman',
                      desc: 'Connect to Podman rootless/rootful engine via URL/IP or Socket',
                      icon: <Server className="h-7 w-7 text-purple-400" />,
                    },
                    {
                      key: 'kubernetes',
                      title: 'Kubernetes',
                      desc: 'Connect to a Kubernetes environment via URL/IP, Agent, or Portainer Sync',
                      icon: <Network className="h-7 w-7 text-blue-400" />,
                    },
                    {
                      key: 'aci',
                      title: 'ACI',
                      desc: 'Connect to Azure Container Instances environment via API',
                      icon: <Cloud className="h-7 w-7 text-indigo-400" />,
                    },
                    {
                      key: 'portainer_sync',
                      title: 'Portainer.io Sync',
                      desc: 'Import & manage all Docker/Kubernetes Environments, Groups & Tags directly from Portainer.io',
                      icon: <Link2 className="h-7 w-7 text-emerald-400" />,
                    },
                  ] as const
                ).map((card) => {
                  const selected = wizPlatform === card.key;
                  return (
                    <button
                      key={card.key}
                      type="button"
                      onClick={() => setWizPlatform(card.key)}
                      className={`relative flex flex-col items-start gap-2 rounded-xl border p-4 text-left transition ${
                        selected
                          ? 'border-cyan-500 bg-cyan-500/10 ring-1 ring-cyan-500/40'
                          : 'border-slate-800 bg-slate-950/70 hover:border-slate-700'
                      }`}
                    >
                      <div className="flex w-full items-center justify-between">
                        {card.icon}
                        <span
                          className={`flex h-4 w-4 items-center justify-center rounded border ${
                            selected ? 'border-cyan-400 bg-cyan-500 text-slate-950' : 'border-slate-600'
                          }`}
                        >
                          {selected && <Check className="h-3 w-3" />}
                        </span>
                      </div>
                      <div className="font-semibold text-slate-100">{card.title}</div>
                      <div className="text-xs text-slate-400">{card.desc}</div>
                    </button>
                  );
                })}
              </div>

              <div className="flex justify-between pt-2">
                <button type="button" onClick={() => setSubTab('environments')} className="seaport-btn-secondary text-xs">
                  {t.endpoints.closeBtn}
                </button>
                <button type="button" onClick={startWizard} className="seaport-btn-primary text-xs">
                  {t.endpoints.startWizard}
                </button>
              </div>
            </div>
          ) : (
            <div className="grid grid-cols-1 gap-5 lg:grid-cols-12">
              {/* Left 8 Columns: Wizard Step 2 Connection Config */}
              <div className="seaport-card space-y-5 p-6 lg:col-span-8">
                <div className="flex items-center justify-between">
                  <div>
                    <div className="flex items-center gap-2 text-xs text-cyan-300">
                      <span className="flex h-5 w-5 items-center justify-center rounded-full bg-cyan-500 font-bold text-slate-950">
                        1
                      </span>
                      <span>
                        {wizPlatform === 'portainer_sync' ? 'Portainer.io Sync' : envTypeLabel(wizPlatform)}
                      </span>
                    </div>
                    <h3 className="mt-1 text-base font-bold text-slate-100">{t.endpoints.wizardStep2Title}</h3>
                  </div>
                </div>

                {wizPlatform === 'portainer_sync' ? (
                  <div className="space-y-4 text-xs">
                    <div className="rounded-lg border border-slate-800 bg-slate-950/80 p-4 space-y-3">
                      <div className="font-semibold text-slate-200">Sync from existing Portainer.io Connection</div>
                      <div className="flex flex-wrap gap-2">
                        {(portainerQ.data || []).map((c) => (
                          <button
                            key={c.id}
                            type="button"
                            onClick={() => setPConnId(c.id)}
                            className={`rounded-lg border px-3 py-1.5 ${
                              (pConnId || portainerQ.data?.[0]?.id) === c.id
                                ? 'border-cyan-500 bg-cyan-500/15 text-cyan-200'
                                : 'border-slate-800 bg-slate-900 text-slate-300'
                            }`}
                          >
                            {c.name} ({c.base_url})
                          </button>
                        ))}
                        {(portainerQ.data || []).length === 0 && (
                          <span className="text-slate-500">No linked Portainer.io servers yet — link one below.</span>
                        )}
                      </div>
                      {(portainerQ.data || []).length > 0 && (
                        <button
                          type="button"
                          disabled={syncing}
                          onClick={() => handleSyncPortainer(pConnId || portainerQ.data?.[0]?.id || '')}
                          className="seaport-btn-primary"
                        >
                          <RefreshCw className={`h-3.5 w-3.5 ${syncing ? 'animate-spin' : ''}`} />
                          Sync Environments, Groups & Tags
                        </button>
                      )}
                    </div>

                    <form onSubmit={handleWizardLinkPortainer} className="rounded-lg border border-slate-800 bg-slate-950/80 p-4 space-y-3">
                      <div className="font-semibold text-slate-200">Or Link a New Portainer.io Server & Import Now</div>
                      <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
                        <input
                          className="seaport-input"
                          placeholder="Connection Name"
                          required
                          value={pName}
                          onChange={(e) => setPName(e.target.value)}
                        />
                        <input
                          className="seaport-input"
                          placeholder="https://portainer.example.com:9443"
                          required
                          value={pURL}
                          onChange={(e) => setPURL(e.target.value)}
                        />
                        <input
                          className="seaport-input"
                          type="password"
                          placeholder="Portainer X-API-Key (ptr_...)"
                          required
                          value={pKey}
                          onChange={(e) => setPKey(e.target.value)}
                        />
                      </div>
                      <div className="flex items-center justify-between">
                        <label className="flex items-center gap-2 text-slate-300">
                          <input
                            type="checkbox"
                            checked={pInsecure}
                            onChange={(e) => setPInsecure(e.target.checked)}
                          />
                          Allow self-signed TLS / Private LAN Portainer
                        </label>
                        <button type="submit" className="seaport-btn-primary">
                          Link & Sync All Environments
                        </button>
                      </div>
                    </form>
                  </div>
                ) : (
                  <form onSubmit={handleWizardConnect} className="space-y-5 text-xs">
                    {/* 4 Connection Method Cards (Matching Screenshot 3) */}
                    <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
                      {(
                        [
                          {
                            k: 'seaport_agent',
                            title: 'Seaport Agent (mTLS)',
                            sub: 'Outbound mTLS + yamux',
                          },
                          {
                            k: 'portainer_agent',
                            title: 'Portainer Agent',
                            sub: 'agent :9001 compatible',
                          },
                          {
                            k: 'docker_api',
                            title: 'API',
                            sub: 'Direct TCP / TLS :2376',
                          },
                          {
                            k: 'socket',
                            title: 'Socket',
                            sub: '/var/run/docker.sock',
                          },
                        ] as const
                      ).map((m) => (
                        <button
                          key={m.k}
                          type="button"
                          onClick={() => {
                            setWizMethod(m.k);
                            if (m.k === 'socket' && !wizAddress) setWizAddress('unix:///var/run/docker.sock');
                          }}
                          className={`rounded-xl border p-3 text-left transition ${
                            wizMethod === m.k
                              ? 'border-sky-500 bg-sky-500/20 text-sky-100'
                              : 'border-slate-800 bg-slate-950/70 text-slate-300 hover:border-slate-700'
                          }`}
                        >
                          <div className="font-semibold">{m.title}</div>
                          <div className="mt-0.5 text-[10px] text-slate-400">{m.sub}</div>
                        </button>
                      ))}
                    </div>

                    {/* Linux & Windows WSL / Windows WCS Tabs + Dark Command Block */}
                    <div className="space-y-2">
                      <div className="flex gap-4 border-b border-slate-800 text-xs">
                        <button
                          type="button"
                          onClick={() => setWizOS('linux_wsl')}
                          className={`border-b-2 pb-1.5 font-semibold ${
                            wizOS === 'linux_wsl' ? 'border-cyan-400 text-cyan-300' : 'border-transparent text-slate-400'
                          }`}
                        >
                          Linux & Windows WSL
                        </button>
                        <button
                          type="button"
                          onClick={() => setWizOS('windows_wcs')}
                          className={`border-b-2 pb-1.5 font-semibold ${
                            wizOS === 'windows_wcs' ? 'border-cyan-400 text-cyan-300' : 'border-transparent text-slate-400'
                          }`}
                        >
                          Windows WCS
                        </button>
                      </div>
                      <pre className="overflow-x-auto rounded-lg border border-slate-800 bg-slate-950 p-3.5 font-mono text-[11px] leading-relaxed text-slate-200">
                        {commandText}
                      </pre>
                      <button
                        type="button"
                        onClick={() => copyText(commandText)}
                        className="seaport-btn-secondary py-1 text-xs"
                      >
                        {wizCopied ? <CheckCircle2 className="h-3.5 w-3.5 text-emerald-400" /> : <Copy className="h-3.5 w-3.5" />}
                        {wizCopied ? t.endpoints.copied : t.endpoints.copyCommand}
                      </button>
                    </div>

                    {/* Name & Environment Address */}
                    <div className="space-y-3">
                      <label className="block space-y-1">
                        <span className="font-semibold text-slate-200">Name*</span>
                        <input
                          className="seaport-input"
                          placeholder="e.g. docker-prod01 / kubernetes-cluster01"
                          required
                          value={wizName}
                          onChange={(e) => setWizName(e.target.value)}
                        />
                      </label>
                      <label className="block space-y-1">
                        <span className="font-semibold text-slate-200">Environment address*</span>
                        <input
                          className="seaport-input font-mono"
                          placeholder="e.g. 10.0.0.10:9001, tcp://192.168.1.80:2376, or unix:///var/run/docker.sock"
                          required={wizMethod !== 'socket'}
                          value={wizAddress}
                          onChange={(e) => setWizAddress(e.target.value)}
                        />
                      </label>
                    </div>

                    {/* Expandable More Settings */}
                    <div className="border-t border-slate-800 pt-3">
                      <button
                        type="button"
                        onClick={() => setWizMoreOpen((v) => !v)}
                        className="flex items-center gap-1.5 font-semibold text-slate-300 hover:text-slate-100"
                      >
                        {wizMoreOpen ? <ChevronDown className="h-4 w-4" /> : <ChevronRight className="h-4 w-4" />}
                        {t.endpoints.moreSettings}
                      </button>

                      {wizMoreOpen && (
                        <div className="mt-3 space-y-3 rounded-lg border border-slate-800 bg-slate-950/60 p-4">
                          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                            <label className="block space-y-1">
                              <span className="text-slate-300">Group</span>
                              <select
                                className="seaport-input"
                                value={wizGroupId}
                                onChange={(e) => setWizGroupId(e.target.value)}
                              >
                                <option value="">Unassigned (Default)</option>
                                {(groupsQ.data || []).map((g) => (
                                  <option key={g.id} value={g.id}>
                                    {g.name}
                                  </option>
                                ))}
                              </select>
                            </label>
                            <label className="block space-y-1">
                              <span className="text-slate-300">Public IP / URL</span>
                              <input
                                className="seaport-input"
                                placeholder="e.g. https://apps.example.com"
                                value={wizPublicURL}
                                onChange={(e) => setWizPublicURL(e.target.value)}
                              />
                            </label>
                          </div>

                          {/* Tags Picker */}
                          <div className="space-y-1">
                            <span className="text-slate-300">Tags</span>
                            <div className="flex flex-wrap gap-1.5">
                              {(tagsQ.data || []).map((tg) => {
                                const active = wizTags.includes(tg.name);
                                return (
                                  <button
                                    key={tg.id}
                                    type="button"
                                    onClick={() =>
                                      setWizTags((prev) =>
                                        active ? prev.filter((x) => x !== tg.name) : [...prev, tg.name]
                                      )
                                    }
                                    className={`rounded-full border px-2.5 py-0.5 ${
                                      active
                                        ? 'border-cyan-500 bg-cyan-500/20 text-cyan-200'
                                        : 'border-slate-800 bg-slate-900 text-slate-400'
                                    }`}
                                  >
                                    #{tg.name}
                                  </button>
                                );
                              })}
                            </div>
                          </div>

                          {/* TLS & Optional Portainer Push */}
                          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
                            <label className="flex items-center gap-2 text-slate-300">
                              <input type="checkbox" checked={wizTLS} onChange={(e) => setWizTLS(e.target.checked)} />
                              Connect with TLS (Encrypted in Vault)
                            </label>
                            <label className="flex items-center gap-2 text-slate-300">
                              <input
                                type="checkbox"
                                checked={wizTLSSkip}
                                onChange={(e) => setWizTLSSkip(e.target.checked)}
                              />
                              Skip TLS server verification
                            </label>
                          </div>

                          {wizTLS && (
                            <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
                              <textarea
                                rows={3}
                                className="seaport-input font-mono text-[10px]"
                                placeholder="CA Certificate PEM (optional)"
                                value={wizCA}
                                onChange={(e) => setWizCA(e.target.value)}
                              />
                              <textarea
                                rows={3}
                                className="seaport-input font-mono text-[10px]"
                                placeholder="Client Cert PEM"
                                value={wizCert}
                                onChange={(e) => setWizCert(e.target.value)}
                              />
                              <textarea
                                rows={3}
                                className="seaport-input font-mono text-[10px]"
                                placeholder="Client Private Key PEM"
                                value={wizKey}
                                onChange={(e) => setWizKey(e.target.value)}
                              />
                            </div>
                          )}

                          {(portainerQ.data || []).length > 0 && (
                            <label className="block space-y-1">
                              <span className="text-slate-300">Also register onto Portainer.io Server (Optional)</span>
                              <select
                                className="seaport-input"
                                value={wizPortainerRegConnId}
                                onChange={(e) => setWizPortainerRegConnId(e.target.value)}
                              >
                                <option value="">Compose Seaport only (do not push to Portainer)</option>
                                {(portainerQ.data || []).map((c) => (
                                  <option key={c.id} value={c.id}>
                                    {c.name} ({c.base_url})
                                  </option>
                                ))}
                              </select>
                            </label>
                          )}
                        </div>
                      )}
                    </div>

                    <div className="flex items-center justify-between pt-2">
                      <button type="submit" className="seaport-btn-primary">
                        {t.endpoints.connectBtn}
                      </button>
                      <div className="flex gap-2">
                        <button type="button" onClick={() => setWizStep(1)} className="seaport-btn-secondary">
                          {t.endpoints.previousBtn}
                        </button>
                        <button type="button" onClick={() => setSubTab('environments')} className="seaport-btn-secondary">
                          {t.endpoints.closeBtn}
                        </button>
                      </div>
                    </div>
                  </form>
                )}

                {wizPlatform === 'portainer_sync' && (
                  <div className="flex justify-between pt-2 text-xs">
                    <button type="button" onClick={() => setWizStep(1)} className="seaport-btn-secondary">
                      {t.endpoints.previousBtn}
                    </button>
                    <button type="button" onClick={() => setSubTab('environments')} className="seaport-btn-primary">
                      View Synced Environments
                    </button>
                  </div>
                )}
              </div>

              {/* Right 4 Columns: New Environments Session Summary (Matching Screenshot 3) */}
              <div className="seaport-card space-y-3 p-5 text-xs lg:col-span-4">
                <div className="flex items-center gap-2 font-bold text-slate-200">
                  <Plus className="h-4 w-4 text-cyan-400" />
                  {t.endpoints.newEnvironments}
                </div>
                {wizCreatedList.length === 0 ? (
                  <div className="rounded-lg border border-dashed border-slate-800 p-4 text-center text-slate-500">
                    Newly connected environments in this wizard session will appear here with their Join Token & install commands.
                  </div>
                ) : (
                  <div className="space-y-3">
                    {wizCreatedList.map((item) => (
                      <div key={item.ep.id} className="space-y-2 rounded-lg border border-slate-800 bg-slate-950 p-3">
                        <div className="flex items-center justify-between">
                          <span className="font-semibold text-cyan-300">{item.ep.name}</span>
                          <span className="rounded bg-emerald-500/15 px-2 py-0.5 text-[10px] text-emerald-300">
                            {item.ep.status}
                          </span>
                        </div>
                        <div className="font-mono text-[11px] text-slate-400">{item.ep.url}</div>
                        {item.commands.join_token && (
                          <div className="rounded border border-amber-500/30 bg-amber-500/10 p-2 font-mono text-[10px] text-amber-200">
                            <div className="mb-1 flex items-center gap-1 font-semibold">
                              <KeyRound className="h-3 w-3" /> One-Time Agent Command:
                            </div>
                            <div className="break-all">{item.commands.linux_wsl}</div>
                          </div>
                        )}
                      </div>
                    ))}
                  </div>
                )}
              </div>
            </div>
          )}
        </div>
      )}

      {/* ==================== TAB 3: ENVIRONMENT GROUPS ==================== */}
      {subTab === 'groups' && (
        <div className="grid grid-cols-1 gap-5 lg:grid-cols-12">
          <form onSubmit={createGroup} className="seaport-card space-y-3 p-5 text-xs lg:col-span-4">
            <div className="text-sm font-bold text-slate-100">Create Environment Group</div>
            <input
              className="seaport-input"
              placeholder="Group name (e.g. Production, Staging, UAT)"
              required
              value={newGroupName}
              onChange={(e) => setNewGroupName(e.target.value)}
            />
            <input
              className="seaport-input"
              placeholder="Description (optional)"
              value={newGroupDesc}
              onChange={(e) => setNewGroupDesc(e.target.value)}
            />
            <button type="submit" className="seaport-btn-primary w-full">
              Create Group
            </button>
          </form>

          <div className="seaport-card overflow-x-auto p-4 text-xs lg:col-span-8">
            <table className="w-full text-left">
              <thead className="border-b border-slate-800 text-slate-400">
                <tr>
                  <th className="py-2">Name</th>
                  <th>Description</th>
                  <th>Environments</th>
                  <th>Source</th>
                  <th className="text-right">Actions</th>
                </tr>
              </thead>
              <tbody>
                {(groupsQ.data || []).map((g) => (
                  <tr key={g.id} className="border-b border-slate-900">
                    <td className="py-2.5 font-semibold text-slate-200">{g.name}</td>
                    <td className="text-slate-400">{g.description || '-'}</td>
                    <td>{g.endpoint_count}</td>
                    <td>
                      {g.portainer_conn_id ? (
                        <span className="rounded bg-indigo-500/15 px-1.5 py-0.5 text-[10px] text-indigo-300">Portainer.io</span>
                      ) : (
                        <span className="text-slate-500">Local</span>
                      )}
                    </td>
                    <td className="text-right">
                      {g.name.toLowerCase() !== 'unassigned' && (
                        <button
                          type="button"
                          onClick={async () => {
                            await apiFetch(`/api/v1/endpoint-groups/${g.id}?org_id=${orgId}`, { method: 'DELETE' });
                            void groupsQ.refetch();
                            void endpointsQ.refetch();
                          }}
                          className="text-rose-400 hover:text-rose-300"
                        >
                          <Trash2 className="inline h-3.5 w-3.5" />
                        </button>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </div>
      )}

      {/* ==================== TAB 4: ENVIRONMENT TAGS ==================== */}
      {subTab === 'tags' && (
        <div className="grid grid-cols-1 gap-5 lg:grid-cols-12">
          <form onSubmit={createTag} className="seaport-card space-y-3 p-5 text-xs lg:col-span-4">
            <div className="text-sm font-bold text-slate-100">Create Tag</div>
            <input
              className="seaport-input"
              placeholder="Tag name (e.g. gpu, ap-southeast-1, pci)"
              required
              value={newTagName}
              onChange={(e) => setNewTagName(e.target.value)}
            />
            <button type="submit" className="seaport-btn-primary w-full">
              Create Tag
            </button>
          </form>

          <div className="seaport-card overflow-x-auto p-4 text-xs lg:col-span-8">
            <table className="w-full text-left">
              <thead className="border-b border-slate-800 text-slate-400">
                <tr>
                  <th className="py-2">Tag</th>
                  <th>Assigned Environments</th>
                  <th>Source</th>
                  <th className="text-right">Actions</th>
                </tr>
              </thead>
              <tbody>
                {(tagsQ.data || []).map((tg) => (
                  <tr key={tg.id} className="border-b border-slate-900">
                    <td className="py-2.5 font-semibold text-cyan-300">#{tg.name}</td>
                    <td>{tg.endpoint_count}</td>
                    <td>
                      {tg.portainer_conn_id ? (
                        <span className="rounded bg-indigo-500/15 px-1.5 py-0.5 text-[10px] text-indigo-300">Portainer.io</span>
                      ) : (
                        <span className="text-slate-500">Local</span>
                      )}
                    </td>
                    <td className="text-right">
                      <button
                        type="button"
                        onClick={async () => {
                          await apiFetch(`/api/v1/endpoint-tags/${tg.id}?org_id=${orgId}`, { method: 'DELETE' });
                          void tagsQ.refetch();
                          void endpointsQ.refetch();
                        }}
                        className="text-rose-400 hover:text-rose-300"
                      >
                        <Trash2 className="inline h-3.5 w-3.5" />
                      </button>
                    </td>
                  </tr>
                ))}
                {(tagsQ.data || []).length === 0 && (
                  <tr>
                    <td colSpan={4} className="py-6 text-center text-slate-500">
                      No tags created yet.
                    </td>
                  </tr>
                )}
              </tbody>
            </table>
          </div>
        </div>
      )}

      {/* ==================== MODAL: EDIT ENVIRONMENT ==================== */}
      {editingEp && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-950/80 p-4">
          <form onSubmit={saveEditModal} className="seaport-card w-full max-w-lg space-y-4 p-6 text-xs">
            <div className="flex items-center justify-between">
              <h3 className="text-sm font-bold text-slate-100">Edit Environment: {editingEp.name}</h3>
              <button type="button" onClick={() => setEditingEp(null)} className="text-slate-400 hover:text-slate-200">
                <X className="h-4 w-4" />
              </button>
            </div>
            <label className="block space-y-1">
              <span className="text-slate-300">Name</span>
              <input className="seaport-input" required value={editName} onChange={(e) => setEditName(e.target.value)} />
            </label>
            <label className="block space-y-1">
              <span className="text-slate-300">URL</span>
              <input className="seaport-input font-mono" required value={editURL} onChange={(e) => setEditURL(e.target.value)} />
            </label>
            <label className="block space-y-1">
              <span className="text-slate-300">Public URL</span>
              <input className="seaport-input" value={editPublicURL} onChange={(e) => setEditPublicURL(e.target.value)} />
            </label>
            <label className="block space-y-1">
              <span className="text-slate-300">Group</span>
              <select className="seaport-input" value={editGroupId} onChange={(e) => setEditGroupId(e.target.value)}>
                {(groupsQ.data || []).map((g) => (
                  <option key={g.id} value={g.id}>
                    {g.name}
                  </option>
                ))}
              </select>
            </label>
            <div className="space-y-1">
              <span className="text-slate-300">Tags</span>
              <div className="flex flex-wrap gap-1.5">
                {(tagsQ.data || []).map((tg) => {
                  const active = editTags.includes(tg.name);
                  return (
                    <button
                      key={tg.id}
                      type="button"
                      onClick={() =>
                        setEditTags((prev) =>
                          active ? prev.filter((x) => x !== tg.name) : [...prev, tg.name]
                        )
                      }
                      className={`rounded-full border px-2.5 py-0.5 ${
                        active
                          ? 'border-cyan-500 bg-cyan-500/20 text-cyan-200'
                          : 'border-slate-800 bg-slate-900 text-slate-400'
                      }`}
                    >
                      #{tg.name}
                    </button>
                  );
                })}
              </div>
            </div>
            {editingEp.portainer_conn_id && (
              <label className="flex items-center gap-2 rounded border border-indigo-500/30 bg-indigo-500/10 p-2.5 text-indigo-200">
                <input
                  type="checkbox"
                  checked={editSyncPortainer}
                  onChange={(e) => setEditSyncPortainer(e.target.checked)}
                />
                Sync changes back to Portainer.io (PUT /api/endpoints/{editingEp.portainer_endpoint_id})
              </label>
            )}
            <div className="flex justify-end gap-2 pt-2">
              <button type="button" onClick={() => setEditingEp(null)} className="seaport-btn-secondary">
                Cancel
              </button>
              <button type="submit" className="seaport-btn-primary">
                Save Changes
              </button>
            </div>
          </form>
        </div>
      )}

      {/* ==================== MODAL: MANAGE ACCESS ==================== */}
      {accessEp && (
        <div className="fixed inset-0 z-50 flex items-center justify-center bg-slate-950/80 p-4">
          <div className="seaport-card w-full max-w-lg space-y-4 p-6 text-xs">
            <div className="flex items-center justify-between">
              <h3 className="flex items-center gap-2 text-sm font-bold text-slate-100">
                <Users className="h-4 w-4 text-sky-400" />
                {t.endpoints.manageAccess}: {accessEp.name}
              </h3>
              <button type="button" onClick={() => setAccessEp(null)} className="text-slate-400 hover:text-slate-200">
                <X className="h-4 w-4" />
              </button>
            </div>
            <p className="text-slate-400">
              When one or more user policies are assigned below, only Org Admins and listed users can view or operate this environment (CWE-639 guarded). Leave empty to inherit Org-level Casbin RBAC.
            </p>
            <div className="max-h-64 space-y-2 overflow-y-auto">
              {(usersQ.data || []).map((u) => {
                const entry = accessDraft.find((d) => d.user_id === u.id);
                return (
                  <div
                    key={u.id}
                    className="flex items-center justify-between rounded-lg border border-slate-800 bg-slate-950 px-3 py-2"
                  >
                    <div>
                      <div className="font-semibold text-slate-200">{u.display_name || u.email}</div>
                      <div className="text-[11px] text-slate-500">{u.email}</div>
                    </div>
                    <select
                      className="seaport-input w-40 py-1 text-xs"
                      value={entry?.role || ''}
                      onChange={(e) => {
                        const role = e.target.value;
                        setAccessDraft((prev) => {
                          const without = prev.filter((x) => x.user_id !== u.id);
                          return role ? [...without, { user_id: u.id, role }] : without;
                        });
                      }}
                    >
                      <option value="">No explicit grant</option>
                      <option value="endpoint_admin">Environment Administrator</option>
                      <option value="operator">Operator (Start/Stop/Deploy)</option>
                      <option value="helpdesk">Helpdesk (Inspect + Logs)</option>
                      <option value="read_only">Read-only</option>
                    </select>
                  </div>
                );
              })}
            </div>
            <div className="flex justify-between pt-2">
              <button
                type="button"
                onClick={() => setAccessDraft([])}
                className="seaport-btn-secondary text-amber-300"
              >
                Clear Restrictions
              </button>
              <div className="flex gap-2">
                <button type="button" onClick={() => setAccessEp(null)} className="seaport-btn-secondary">
                  Cancel
                </button>
                <button type="button" onClick={saveManageAccess} className="seaport-btn-primary">
                  Update Access
                </button>
              </div>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
