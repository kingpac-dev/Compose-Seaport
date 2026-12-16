import { useEffect, useMemo, useState, type ReactNode } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Activity,
  ArrowDown,
  ArrowDownUp,
  ArrowRight,
  ArrowUp,
  Check,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Copy,
  Edit3,
  Eye,
  FolderKanban,
  Globe,
  KeyRound,
  LifeBuoy,
  Lock,
  Plug,
  Plus,
  Radio,
  RefreshCw,
  Search,
  Server,
  Shield,
  ShieldCheck,
  Tag,
  Terminal,
  Trash2,
  Users,
  Wrench,
  X,
  Zap,
} from 'lucide-react';
import {
  apiFetch,
  type EndpointAccessItem,
  type EndpointGroupItem,
  type EndpointItem,
  type EndpointTagItem,
  type WizardCommands,
} from '../api/client';
import { PlatformBadgeIcon } from '../components/PlatformIcons';
import { copyToClipboard } from '../api/clipboard';
import { useConfirm } from '../components/ConfirmDialog';
import { TableRowsSkeleton } from '../components/Skeleton';
import { useToast } from '../components/ToastProvider';
import { useDebouncedValue } from '../hooks/useDebouncedValue';
import { useI18n } from '../i18n';

interface Props {
  orgId: string;
  activeEndpointId: string;
  publicURL?: string;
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
      return 'Docker Standalone';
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

function sanitizeNodeLabel(name: string): string {
  const cleaned = name
    .toLowerCase()
    .trim()
    .replace(/[\s.]+/g, '-')
    .replace(/[^a-z0-9_-]/g, '')
    .replace(/^[-_]+|[-_]+$/g, '')
    .slice(0, 48);
  return cleaned || 'seaport-node-01';
}

function buildLocalWizardCommands(
  platform: PlatformKind,
  method: ConnectMethod,
  name: string,
  address: string,
  publicURL: string,
  token: string
): WizardCommands {
  const pub = (publicURL || window.location.origin).replace(/\/+$/, '');
  let hostOnly = 'seaport-host';
  try {
    hostOnly = new URL(pub).hostname || hostOnly;
  } catch {
    hostOnly = window.location.hostname || hostOnly;
  }
  const tunnelHost = `${hostOnly}:8443`;
  const tok = token || '<JOIN_TOKEN_AUTO_GENERATED_ON_CONNECT>';
  const nodeLabel = sanitizeNodeLabel(name);

  if (method === 'portainer_agent') {
    if (platform === 'kubernetes') {
      return {
        join_token: token,
        linux_wsl: 'kubectl apply -n portainer -f https://downloads.portainer.io/ce-latest/portainer-agent-k8s-nodeport.yaml',
        windows_wcs: 'kubectl apply -n portainer -f https://downloads.portainer.io/ce-latest/portainer-agent-k8s-lb.yaml',
      };
    }
    if (platform === 'docker_swarm') {
      return {
        join_token: token,
        linux_wsl: [
          'docker network create --driver overlay portainer_agent_network',
          'docker service create \\',
          '  --name portainer_agent \\',
          '  --network portainer_agent_network \\',
          '  -p 9001:9001/tcp \\',
          '  --mode global \\',
          '  --mount type=bind,src=/var/run/docker.sock,dst=/var/run/docker.sock \\',
          '  --mount type=bind,src=/var/lib/docker/volumes,dst=/var/lib/docker/volumes \\',
          '  portainer/agent:2.21.5',
        ].join('\n'),
        windows_wcs: 'docker service create --name portainer_agent -p 9001:9001/tcp --mode global portainer/agent:2.21.5',
      };
    }
    return {
      join_token: token,
      linux_wsl: [
        'docker run -d \\',
        '  -p 9001:9001 \\',
        '  --name portainer_agent \\',
        '  --restart=always \\',
        '  -v /var/run/docker.sock:/var/run/docker.sock \\',
        '  -v /var/lib/docker/volumes:/var/lib/docker/volumes \\',
        '  -v /:/host \\',
        '  portainer/agent:2.21.5',
      ].join('\n'),
      windows_wcs: [
        'docker run -d `',
        '  -p 9001:9001 `',
        '  --name portainer_agent `',
        '  --restart=always `',
        '  -v //./pipe/docker_engine://./pipe/docker_engine `',
        '  -v C:\\ProgramData\\docker\\volumes:C:\\ProgramData\\docker\\volumes `',
        '  portainer/agent:2.21.5',
      ].join('\n'),
    };
  }

  if (method === 'socket') {
    if (platform === 'podman') {
      return {
        linux_wsl: 'systemctl --user enable --now podman.socket\n# Socket URL: unix:///run/podman/podman.sock',
        windows_wcs: '# Podman machine pipe: npipe:////./pipe/podman-machine-default',
      };
    }
    return {
      linux_wsl: 'unix:///var/run/docker.sock  # Mounted directly into Compose Seaport container/host',
      windows_wcs: 'npipe:////./pipe/docker_engine  # Docker Desktop Windows Named Pipe',
    };
  }

  if (method === 'docker_api') {
    if (platform === 'aci') {
      return {
        linux_wsl: 'az ad sp create-for-rbac --name seaport-aci --role Contributor',
        windows_wcs: 'az ad sp create-for-rbac --name seaport-aci --role Contributor',
      };
    }
    if (platform === 'podman') {
      return {
        linux_wsl: `podman system service --time=0 tcp://0.0.0.0:8888\n# Connect via tcp://${address || '10.0.0.10'}:8888`,
        windows_wcs: `# Expose Podman API or use Seaport Outbound mTLS Agent on ${address || '10.0.0.10'}`,
      };
    }
    if (platform === 'kubernetes') {
      return {
        linux_wsl: 'kubectl cluster-info && kubectl get nodes -o wide',
        windows_wcs: 'kubectl cluster-info ; kubectl get nodes -o wide',
      };
    }
    return {
      linux_wsl: `# Enable Docker TLS API (port 2376) on ${address || '0.0.0.0'} and paste ca.pem / cert.pem / key.pem below.\ndockerd -H unix:///var/run/docker.sock -H tcp://0.0.0.0:2376 --tlsverify`,
      windows_wcs: `# Enable Docker Engine TLS on TCP 2376 on ${address || '10.0.0.10'} (or use Outbound Seaport Agent for zero open ports).`,
    };
  }

  if (method === 'kubernetes_api') {
    const k8sURL = address || 'https://10.0.0.10:6443';
    return {
      linux_wsl: `# Configure direct Kubernetes API HTTPS endpoint (${k8sURL})\nkubectl cluster-info --server='${k8sURL}'\nkubectl config view --minify --raw`,
      windows_wcs: `# Configure direct Kubernetes API HTTPS endpoint (${k8sURL})\nkubectl cluster-info --server='${k8sURL}'`,
    };
  }

  return {
    join_token: token,
    linux_wsl: [
      `curl -fsSL '${pub}/api/v1/nodes/install.sh?token=${tok}' | sudo sh`,
      '# Or run as Docker container:',
      'docker run -d \\',
      '  --name seaport-agent \\',
      '  --restart=always \\',
      `  -e SEAPORT_CONTROL_URL='${pub}' \\`,
      `  -e SEAPORT_TUNNEL_ADDR='${tunnelHost}' \\`,
      `  -e SEAPORT_JOIN_TOKEN='${tok}' \\`,
      `  -e SEAPORT_NODE_NAME='${nodeLabel}' \\`,
      '  -v /var/run/docker.sock:/var/run/docker.sock \\',
      '  -v /opt/stacks:/opt/stacks \\',
      '  ghcr.io/kingpac-dev/compose-seaport-agent:latest',
    ].join('\n'),
    windows_wcs: [
      'docker run -d `',
      '  --name seaport-agent `',
      '  --restart=always `',
      `  -e SEAPORT_CONTROL_URL='${pub}' \``,
      `  -e SEAPORT_TUNNEL_ADDR='${tunnelHost}' \``,
      `  -e SEAPORT_JOIN_TOKEN='${tok}' \``,
      `  -e SEAPORT_NODE_NAME='${nodeLabel}' \``,
      '  -v //./pipe/docker_engine://./pipe/docker_engine `',
      '  ghcr.io/kingpac-dev/compose-seaport-agent:latest',
    ].join('\n'),
  };
}

export function EndpointsPage({ orgId, activeEndpointId, publicURL = '', onSelectEndpoint, onOpenResources }: Props) {
  const { t } = useI18n();
  const toast = useToast();
  const confirm = useConfirm();
  const [subTab, setSubTab] = useState<SubTab>('environments');

  // Table filter & sort state
  const [search, setSearch] = useState('');
  const debouncedSearch = useDebouncedValue(search, 250);
  const [groupFilter, setGroupFilter] = useState('');
  const [sourceFilter, setSourceFilter] = useState<'all' | 'native' | 'portainer'>('all');
  const [sortBy, setSortBy] = useState<SortField>('name');
  const [sortDir, setSortDir] = useState<'asc' | 'desc'>('asc');
  const [pageSize, setPageSize] = useState<number>(25);
  const [pageIdx, setPageIdx] = useState<number>(0);
  const [selectedIds, setSelectedIds] = useState<string[]>([]);
  const [deleteOnPortainer, setDeleteOnPortainer] = useState(false);

  // Feedback & inspector
  const [inspectedEndpoint, setInspectedEndpoint] = useState<EndpointItem | null>(null);
  const [pingingId, setPingingId] = useState('');
  const [pingingAll, setPingingAll] = useState(false);
  const [syncing, setSyncing] = useState(false);

  // Modals: Edit & Manage Access
  const qc = useQueryClient();
  const [editingEp, setEditingEp] = useState<EndpointItem | null>(null);
  const [editName, setEditName] = useState('');
  const [editURL, setEditURL] = useState('');
  const [editPublicURL, setEditPublicURL] = useState('');
  const [editGroupId, setEditGroupId] = useState('');
  const [editTags, setEditTags] = useState<string[]>([]);
  const [editTLS, setEditTLS] = useState(false);
  const [editTLSSkip, setEditTLSSkip] = useState(false);
  const [editCA, setEditCA] = useState('');
  const [editCert, setEditCert] = useState('');
  const [editKey, setEditKey] = useState('');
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
  const [debouncedWizName, setDebouncedWizName] = useState('');
  const [debouncedWizAddress, setDebouncedWizAddress] = useState('');
  const [wizPublicURL, setWizPublicURL] = useState('');
  const [wizGroupId, setWizGroupId] = useState('');
  const [wizTags, setWizTags] = useState<string[]>([]);
  const [quickTagInput, setQuickTagInput] = useState('');
  const [wizTLS, setWizTLS] = useState(false);
  const [wizTLSSkip, setWizTLSSkip] = useState(false);
  const [wizCA, setWizCA] = useState('');
  const [wizCert, setWizCert] = useState('');
  const [wizKey, setWizKey] = useState('');
  const [wizMoreOpen, setWizMoreOpen] = useState(false);
  const [wizPortainerRegConnId, setWizPortainerRegConnId] = useState('');
  const [wizAccessDraft, setWizAccessDraft] = useState<Array<{ user_id: string; role: string }>>([]);
  const [previewJoinToken, setPreviewJoinToken] = useState('');
  const [mintingToken, setMintingToken] = useState(false);
  const [wizCopied, setWizCopied] = useState(false);
  const [copiedCardId, setCopiedCardId] = useState('');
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
  const [editingGroupId, setEditingGroupId] = useState('');
  const [editGroupName, setEditGroupName] = useState('');
  const [editGroupDesc, setEditGroupDesc] = useState('');
  const [newTagName, setNewTagName] = useState('');

  useEffect(() => {
    setSearch('');
    setGroupFilter('');
    setPageIdx(0);
    setSelectedIds([]);
    setInspectedEndpoint(null);
    setEditingEp(null);
    setAccessEp(null);
    setWizCreatedList([]);
    setPreviewJoinToken('');
  }, [orgId]);

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setEditingEp(null);
        setAccessEp(null);
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, []);

  useEffect(() => {
    const timer = window.setTimeout(() => {
      setDebouncedWizName(wizName);
      setDebouncedWizAddress(wizAddress);
    }, 300);
    return () => window.clearTimeout(timer);
  }, [wizName, wizAddress]);

  // Queries
  const endpointsQ = useQuery({
    queryKey: ['endpoints', orgId, debouncedSearch, groupFilter, sourceFilter, sortBy, sortDir],
    queryFn: () => {
      const qs = new URLSearchParams({
        org_id: orgId,
        search: debouncedSearch,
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
    queryFn: () => apiFetch<{ users: UserSummary[] }>('/api/v1/users'),
    enabled: !!accessEp || (subTab === 'wizard' && wizStep === 2),
    retry: false,
  });

  const wizCmdQ = useQuery({
    queryKey: ['wizard_cmds', wizPlatform, wizMethod, debouncedWizName, debouncedWizAddress, previewJoinToken],
    queryFn: () => {
      const qs = new URLSearchParams({
        env_type: wizPlatform === 'portainer_sync' ? 'docker_standalone' : wizPlatform,
        connect_mode: wizMethod,
        name: debouncedWizName,
        url: debouncedWizAddress,
        token: previewJoinToken,
      });
      return apiFetch<WizardCommands>(`/api/v1/endpoints/wizard-commands?${qs.toString()}`);
    },
    enabled: subTab === 'wizard' && wizStep === 2 && wizPlatform !== 'portainer_sync',
  });

  const orgUsers = usersQ.data?.users || [];
  const allEndpoints = endpointsQ.data || [];
  const paginatedEndpoints = useMemo(() => {
    if (pageSize <= 0) return allEndpoints;
    const start = pageIdx * pageSize;
    return allEndpoints.slice(start, start + pageSize);
  }, [allEndpoints, pageIdx, pageSize]);

  useEffect(() => {
    if (pageSize > 0) {
      const maxPage = Math.max(0, Math.ceil(allEndpoints.length / pageSize) - 1);
      if (pageIdx > maxPage) {
        setPageIdx(maxPage);
      }
    }
  }, [allEndpoints.length, pageSize, pageIdx]);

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
    const ok = await confirm({
      title: `Remove ${selectedIds.length} selected environment(s)?`,
      description: deleteOnPortainer
        ? 'Removes the selected endpoints from Compose Seaport and the linked Portainer.io server.'
        : 'Removes the selected environment registrations from Compose Seaport.',
      confirmLabel: 'Remove Environments',
      tone: 'danger',
    });
    if (!ok) return;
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
      toast.success(`Removed ${res.deleted} environment(s).`);
      void endpointsQ.refetch();
      void qc.invalidateQueries({ queryKey: ['endpoints_sidebar'] });
      void groupsQ.refetch();
      void tagsQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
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
      toast.success(`Checked "${refreshed.name}": status=${refreshed.status}`);
      void endpointsQ.refetch();
      void qc.invalidateQueries({ queryKey: ['endpoints_sidebar'] });
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setPingingId('');
    }
  }

  async function handlePingAll() {
    setPingingAll(true);
    try {
      const qs = orgId ? `?org_id=${encodeURIComponent(orgId)}` : '';
      const res = await apiFetch<{ total: number; online: number; offline: number; items: EndpointItem[] }>(
        `/api/v1/endpoints/ping-all${qs}`,
        { method: 'POST' }
      );
      toast.success(`Pinged ${res.total} endpoints: ${res.online} online, ${res.offline} offline.`);
      void endpointsQ.refetch();
      void qc.invalidateQueries({ queryKey: ['endpoints_sidebar'] });
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setPingingAll(false);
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
        toast.warning('No Portainer.io server linked yet. Link one via Quick Setup Wizard -> Portainer.io Sync or Portainer Bridge.');
      } else if (sum.errors && sum.errors.length > 0) {
        toast.warning(`Synced ${sum.endpoints_synced} environments (${sum.groups_synced} groups, ${sum.tags_synced} tags) with warnings: ${sum.errors.join('; ')}`);
      } else {
        toast.success(`Synced ${sum.endpoints_synced} environments, ${sum.groups_synced} groups, and ${sum.tags_synced} tags from Portainer.io.`);
      }
      void endpointsQ.refetch();
      void qc.invalidateQueries({ queryKey: ['endpoints_sidebar'] });
      void groupsQ.refetch();
      void tagsQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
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
    setEditTLS(Boolean(ep.tls_enabled));
    setEditTLSSkip(Boolean(ep.tls_skip_verify));
    setEditCA('');
    setEditCert('');
    setEditKey('');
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
          tls_enabled: editTLS,
          tls_skip_verify: editTLSSkip,
          ...(editCA.trim() ? { tls_ca_pem: editCA.trim() } : {}),
          ...(editCert.trim() ? { tls_cert_pem: editCert.trim() } : {}),
          ...(editKey.trim() ? { tls_key_pem: editKey.trim() } : {}),
          sync_to_portainer: editSyncPortainer,
        }),
      });
      if (inspectedEndpoint?.id === updated.id) setInspectedEndpoint(updated);
      if (activeEndpointId === updated.id) onSelectEndpoint(updated);
      setEditingEp(null);
      toast.success(`Updated environment "${updated.name}".`);
      void endpointsQ.refetch();
      void qc.invalidateQueries({ queryKey: ['endpoints_sidebar'] });
      void groupsQ.refetch();
      void tagsQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    }
  }

  async function openManageAccess(ep: EndpointItem) {
    setAccessEp(ep);
    try {
      const cur = await apiFetch<EndpointAccessItem[]>(`/api/v1/endpoints/${ep.id}/access`);
      setAccessDraft(cur.map((c) => ({ user_id: c.user_id, role: c.role })));
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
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
      toast.success(`Access policies updated for "${accessEp.name}".`);
      void endpointsQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    }
  }

  function startWizard() {
    setPreviewJoinToken('');
    if (wizPlatform === 'kubernetes') {
      setWizMethod('kubernetes_api');
    } else if (wizPlatform === 'podman' || wizPlatform === 'aci') {
      setWizMethod('docker_api');
    } else {
      setWizMethod('seaport_agent');
    }
    setWizAddress('');
    setWizStep(2);
  }

  function selectConnectMethod(m: ConnectMethod) {
    setWizMethod(m);
    if (m === 'socket') {
      setWizAddress(wizPlatform === 'podman' ? 'unix:///run/podman/podman.sock' : 'unix:///var/run/docker.sock');
    } else if (wizAddress === 'unix:///var/run/docker.sock' || wizAddress === 'unix:///run/podman/podman.sock') {
      setWizAddress('');
    }
  }

  async function handleMintPreviewToken() {
    setMintingToken(true);
    try {
      const res = await apiFetch<{ token: string }>('/api/v1/nodes/tokens', {
        method: 'POST',
        body: JSON.stringify({
          org_id: orgId,
          node_name: sanitizeNodeLabel(wizName),
          role: 'runtime',
        }),
      });
      setPreviewJoinToken(res.token);
      toast.success('One-time Join Token generated directly in command block.');
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    } finally {
      setMintingToken(false);
    }
  }

  async function handleAddQuickTag() {
    const trimmed = quickTagInput.trim();
    if (!trimmed) return;
    try {
      await apiFetch('/api/v1/endpoint-tags', {
        method: 'POST',
        body: JSON.stringify({ org_id: orgId, name: trimmed }),
      });
      setQuickTagInput('');
      if (!wizTags.includes(trimmed)) {
        setWizTags((prev) => [...prev, trimmed]);
      }
      void tagsQ.refetch();
    } catch {
      // Tag may already exist — select it directly
      if (!wizTags.includes(trimmed)) {
        setWizTags((prev) => [...prev, trimmed]);
      }
      setQuickTagInput('');
    }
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
          join_token: previewJoinToken,
          register_on_portainer_conn_id: wizPortainerRegConnId,
          access_policies: wizAccessDraft,
        }),
      });
      setWizCreatedList((prev) => [{ ep: res.endpoint, commands: res.commands }, ...prev]);
      setWizName('');
      if (wizMethod !== 'socket') {
        setWizAddress('');
      }
      setWizPublicURL('');
      setPreviewJoinToken('');
      setWizAccessDraft([]);
      toast.success(`Environment "${res.endpoint.name}" registered (${res.endpoint.status}).`);
      void endpointsQ.refetch();
      void qc.invalidateQueries({ queryKey: ['endpoints_sidebar'] });
      void groupsQ.refetch();
      void tagsQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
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
      toast.error(err instanceof Error ? err.message : String(err));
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
      toast.success('Endpoint group created.');
      void groupsQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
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
      toast.success('Endpoint tag created.');
      void tagsQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    }
  }

  async function saveEditGroup(id: string) {
    try {
      const existing = (groupsQ.data || []).find((g) => g.id === id);
      await apiFetch(`/api/v1/endpoint-groups/${encodeURIComponent(id)}?org_id=${encodeURIComponent(orgId)}`, {
        method: 'PUT',
        body: JSON.stringify({
          name: editGroupName.trim(),
          description: editGroupDesc.trim(),
          tags: existing?.tags ?? [],
        }),
      });
      setEditingGroupId('');
      toast.success(`Updated group "${editGroupName.trim()}".`);
      void groupsQ.refetch();
      void endpointsQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    }
  }

  async function copyText(txt: string, cardId = '') {
    if (!txt) return;
    const ok = await copyToClipboard(txt);
    if (!ok) {
      toast.error('Clipboard copy failed — copy the command manually.');
      return;
    }
    if (cardId) {
      setCopiedCardId(cardId);
      setTimeout(() => setCopiedCardId(''), 1800);
    } else {
      setWizCopied(true);
      setTimeout(() => setWizCopied(false), 1800);
    }
  }

  const localCmds = buildLocalWizardCommands(
    wizPlatform,
    wizMethod,
    wizName,
    wizAddress,
    publicURL,
    previewJoinToken
  );
  const activeCmds = wizCmdQ.data ?? localCmds;
  const commandText = activeCmds[wizOS] || '';
  const commandLines = commandText.split('\n');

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
                  <Search className="pointer-events-none absolute left-2.5 top-2 h-3.5 w-3.5 text-slate-400" />
                  <input
                    data-seaport-search
                    className="seaport-input w-56 py-1.5 pl-8 pr-7 text-xs"
                    placeholder={t.endpoints.searchPlaceholder}
                    value={search}
                    onChange={(e) => {
                      setSearch(e.target.value);
                      setPageIdx(0);
                    }}
                  />
                  {search && (
                    <button
                      type="button"
                      onClick={() => {
                        setSearch('');
                        setPageIdx(0);
                      }}
                      className="absolute right-2 top-1.5 text-slate-400 hover:text-slate-200"
                      aria-label="Clear search"
                    >
                      <X className="h-3.5 w-3.5" />
                    </button>
                  )}
                </div>

                <button
                  type="button"
                  disabled={pingingAll}
                  onClick={() => void handlePingAll()}
                  className="seaport-btn-secondary py-1.5 text-xs disabled:opacity-50"
                >
                  <Radio className={`h-3.5 w-3.5 text-emerald-400 ${pingingAll ? 'animate-pulse' : ''}`} />
                  {pingingAll ? 'Pinging...' : 'Ping All'}
                </button>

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
                  className={`rounded-full border px-2.5 py-0.5 ${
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
                    className={`rounded-full border px-2.5 py-0.5 ${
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
              {endpointsQ.isLoading ? (
                <TableRowsSkeleton rows={6} cols={6} />
              ) : (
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
                    <th className="py-2.5" aria-sort={sortBy === 'name' ? (sortDir === 'asc' ? 'ascending' : 'descending') : 'none'}>
                      <button type="button" onClick={() => toggleSort('name')} className="flex items-center gap-1 hover:text-slate-200">
                        Name {sortBy === 'name' ? (sortDir === 'asc' ? <ArrowUp className="h-3 w-3 text-cyan-400" /> : <ArrowDown className="h-3 w-3 text-cyan-400" />) : <ArrowDownUp className="h-3 w-3 opacity-50" />}
                      </button>
                    </th>
                    <th aria-sort={sortBy === 'type' ? (sortDir === 'asc' ? 'ascending' : 'descending') : 'none'}>
                      <button type="button" onClick={() => toggleSort('type')} className="flex items-center gap-1 hover:text-slate-200">
                        Type {sortBy === 'type' ? (sortDir === 'asc' ? <ArrowUp className="h-3 w-3 text-cyan-400" /> : <ArrowDown className="h-3 w-3 text-cyan-400" />) : <ArrowDownUp className="h-3 w-3 opacity-50" />}
                      </button>
                    </th>
                    <th aria-sort={sortBy === 'url' ? (sortDir === 'asc' ? 'ascending' : 'descending') : 'none'}>
                      <button type="button" onClick={() => toggleSort('url')} className="flex items-center gap-1 hover:text-slate-200">
                        URL {sortBy === 'url' ? (sortDir === 'asc' ? <ArrowUp className="h-3 w-3 text-cyan-400" /> : <ArrowDown className="h-3 w-3 text-cyan-400" />) : <ArrowDownUp className="h-3 w-3 opacity-50" />}
                      </button>
                    </th>
                    <th aria-sort={sortBy === 'group_name' ? (sortDir === 'asc' ? 'ascending' : 'descending') : 'none'}>
                      <button type="button" onClick={() => toggleSort('group_name')} className="flex items-center gap-1 hover:text-slate-200">
                        Group Name {sortBy === 'group_name' ? (sortDir === 'asc' ? <ArrowUp className="h-3 w-3 text-cyan-400" /> : <ArrowDown className="h-3 w-3 text-cyan-400" />) : <ArrowDownUp className="h-3 w-3 opacity-50" />}
                      </button>
                    </th>
                    <th aria-sort={sortBy === 'status' ? (sortDir === 'asc' ? 'ascending' : 'descending') : 'none'}>
                      <button type="button" onClick={() => toggleSort('status')} className="flex items-center gap-1 hover:text-slate-200">
                        Status {sortBy === 'status' ? (sortDir === 'asc' ? <ArrowUp className="h-3 w-3 text-cyan-400" /> : <ArrowDown className="h-3 w-3 text-cyan-400" />) : <ArrowDownUp className="h-3 w-3 opacity-50" />}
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
                            <span className="flex items-center gap-1.5 text-slate-200">
                              <PlatformBadgeIcon envType={ep.env_type} className="h-4 w-4" />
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
              )}
            </div>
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
                  <PlatformBadgeIcon envType={inspectedEndpoint.env_type} className="h-5 w-5" />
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

      {/* ==================== TAB 2: 2-STEP QUICK SETUP WIZARD & MANAGE ACCESS ==================== */}
      {subTab === 'wizard' && (
        <div className="space-y-4">
          {/* Visual 3-Stage Stepper matching Diagram */}
          <div className="seaport-card flex flex-wrap items-center justify-between gap-3 px-5 py-3 text-xs">
            <div className="flex flex-wrap items-center gap-3">
              <button
                type="button"
                onClick={() => setWizStep(1)}
                className={`flex items-center gap-2 rounded-lg px-2.5 py-1 font-semibold transition ${
                  wizStep === 1 ? 'bg-cyan-500/20 text-cyan-300 ring-1 ring-cyan-500/40' : 'text-emerald-300'
                }`}
              >
                <span className="flex h-5 w-5 items-center justify-center rounded-full bg-cyan-500 text-[11px] font-bold text-slate-950">
                  {wizStep === 2 ? <Check className="h-3 w-3" /> : '1'}
                </span>
                Step 1: Select Platform
              </button>
              <ArrowRight className="h-3.5 w-3.5 text-slate-600" />
              <div
                className={`flex items-center gap-2 rounded-lg px-2.5 py-1 font-semibold ${
                  wizStep === 2 ? 'bg-cyan-500/20 text-cyan-300 ring-1 ring-cyan-500/40' : 'text-slate-400'
                }`}
              >
                <span
                  className={`flex h-5 w-5 items-center justify-center rounded-full text-[11px] font-bold ${
                    wizStep === 2 ? 'bg-cyan-500 text-slate-950' : 'bg-slate-800 text-slate-400'
                  }`}
                >
                  2
                </span>
                Step 2: Connect &amp; Copy Command
              </div>
              <ArrowRight className="h-3.5 w-3.5 text-slate-600" />
              <div className="flex items-center gap-2 rounded-lg border border-indigo-500/30 bg-indigo-500/10 px-2.5 py-1 font-semibold text-indigo-300">
                <Shield className="h-3.5 w-3.5" />
                Manage Access — CWE-639 RBAC
              </div>
            </div>
            <div className="flex items-center gap-1.5 rounded-full border border-emerald-500/30 bg-emerald-500/10 px-2.5 py-0.5 text-[11px] text-emerald-300">
              <Lock className="h-3 w-3" /> Envelope Vault AES-256-GCM
            </div>
          </div>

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
                    },
                    {
                      key: 'docker_swarm',
                      title: 'Docker Swarm',
                      desc: 'Connect to Docker Swarm cluster manager via URL/IP, Agent or Socket',
                    },
                    {
                      key: 'podman',
                      title: 'Podman',
                      desc: 'Connect to Podman rootless/rootful engine via URL/IP or Socket',
                    },
                    {
                      key: 'kubernetes',
                      title: 'Kubernetes',
                      desc: 'Connect to a Kubernetes environment via URL/IP, Agent, or Portainer Sync',
                    },
                    {
                      key: 'aci',
                      title: 'ACI',
                      desc: 'Connect to Azure Container Instances environment via API',
                    },
                    {
                      key: 'portainer_sync',
                      title: 'Portainer.io Sync',
                      desc: 'Import & manage all Docker/Kubernetes Environments, Groups & Tags directly from Portainer.io',
                    },
                  ] as const
                ).map((card) => {
                  const selected = wizPlatform === card.key;
                  return (
                    <button
                      key={card.key}
                      type="button"
                      onClick={() => setWizPlatform(card.key)}
                      className={`relative flex flex-col items-start gap-2.5 rounded-xl border p-4 text-left transition ${
                        selected
                          ? 'border-cyan-500 bg-cyan-500/10 ring-1 ring-cyan-500/40'
                          : 'border-slate-800 bg-slate-950/70 hover:border-slate-700'
                      }`}
                    >
                      <div className="flex w-full items-center justify-between">
                        <div className="flex h-10 w-10 items-center justify-center rounded-xl border border-slate-800 bg-slate-900/90">
                          <PlatformBadgeIcon envType={card.key} className="h-7 w-7" />
                        </div>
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
                  {t.endpoints.startWizard} <ArrowRight className="h-3.5 w-3.5" />
                </button>
              </div>
            </div>
          ) : (
            <div className="grid grid-cols-1 gap-5 lg:grid-cols-12">
              {/* Left 8 Columns: Step 2 Connect & Copy Command */}
              <div className="seaport-card space-y-5 p-6 lg:col-span-8">
                <div className="flex items-center justify-between">
                  <div className="flex items-center gap-3">
                    <div className="flex h-10 w-10 items-center justify-center rounded-xl border border-slate-800 bg-slate-950">
                      <PlatformBadgeIcon envType={wizPlatform} className="h-7 w-7" />
                    </div>
                    <div>
                      <div className="text-xs font-semibold text-cyan-300">
                        {wizPlatform === 'portainer_sync' ? 'Portainer.io Sync' : envTypeLabel(wizPlatform)}
                      </div>
                      <h3 className="text-base font-bold text-slate-100">{t.endpoints.wizardStep2Title}</h3>
                    </div>
                  </div>
                </div>

                {wizPlatform === 'portainer_sync' ? (
                  <div className="space-y-4 text-xs">
                    <div className="space-y-3 rounded-lg border border-slate-800 bg-slate-950/80 p-4">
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
                          Sync Environments, Groups &amp; Tags
                        </button>
                      )}
                    </div>

                    <form onSubmit={handleWizardLinkPortainer} className="space-y-3 rounded-lg border border-slate-800 bg-slate-950/80 p-4">
                      <div className="font-semibold text-slate-200">Or Link a New Portainer.io Server &amp; Import Now</div>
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
                          Link &amp; Sync All Environments
                        </button>
                      </div>
                    </form>
                  </div>
                ) : (
                  <form onSubmit={handleWizardConnect} className="space-y-5 text-xs">
                    {/* 4 Connection Method Cards with Authentic Icons */}
                    <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
                      {(
                        (wizPlatform === 'kubernetes'
                          ? [
                              {
                                k: 'kubernetes_api' as ConnectMethod,
                                title: 'Kubernetes API',
                                sub: 'Direct HTTPS :6443 / kubeconfig',
                                icon: <Globe className="h-5 w-5 text-sky-400" />,
                              },
                              {
                                k: 'portainer_agent' as ConnectMethod,
                                title: 'Portainer Agent',
                                sub: 'NodePort :30778 / :9001',
                                icon: <Zap className="h-5 w-5 text-emerald-400" />,
                              },
                              {
                                k: 'seaport_agent' as ConnectMethod,
                                title: 'Seaport Agent',
                                sub: 'mTLS 1.3 + yamux',
                                icon: <ShieldCheck className="h-5 w-5 text-cyan-400" />,
                              },
                              {
                                k: 'edge_agent' as ConnectMethod,
                                title: 'Edge Agent',
                                sub: 'Outbound tunnel',
                                icon: <Terminal className="h-5 w-5 text-indigo-400" />,
                              },
                            ]
                          : [
                              {
                                k: 'seaport_agent' as ConnectMethod,
                                title: 'Seaport Agent',
                                sub: 'mTLS 1.3 + yamux',
                                icon: <ShieldCheck className="h-5 w-5 text-cyan-400" />,
                              },
                              {
                                k: 'portainer_agent' as ConnectMethod,
                                title: 'Portainer Agent',
                                sub: 'Port :9001 compatible',
                                icon: <Zap className="h-5 w-5 text-emerald-400" />,
                              },
                              {
                                k: 'docker_api' as ConnectMethod,
                                title: 'API',
                                sub: 'Direct TCP / TLS :2376',
                                icon: <Globe className="h-5 w-5 text-sky-400" />,
                              },
                              {
                                k: 'socket' as ConnectMethod,
                                title: 'Socket',
                                sub: '/var/run/docker.sock',
                                icon: <Plug className="h-5 w-5 text-indigo-400" />,
                              },
                            ]) as Array<{ k: ConnectMethod; title: string; sub: string; icon: ReactNode }>
                      ).map((m) => (
                        <button
                          key={m.k}
                          type="button"
                          onClick={() => selectConnectMethod(m.k)}
                          className={`flex flex-col gap-1.5 rounded-xl border p-3 text-left transition ${
                            wizMethod === m.k
                              ? 'border-cyan-500 bg-cyan-500/15 text-slate-100 ring-1 ring-cyan-500/40'
                              : 'border-slate-800 bg-slate-950/70 text-slate-300 hover:border-slate-700'
                          }`}
                        >
                          <div className="flex items-center justify-between">
                            {m.icon}
                            {wizMethod === m.k && <CheckCircle2 className="h-3.5 w-3.5 text-cyan-400" />}
                          </div>
                          <div className="font-semibold">{m.title}</div>
                          <div className="text-[10px] text-slate-400">{m.sub}</div>
                        </button>
                      ))}
                    </div>

                    {/* Numbered Terminal Command Frame with Integrated Tabs + Copy & Token Generator */}
                    <div className="overflow-hidden rounded-xl border border-slate-800 bg-slate-950">
                      <div className="flex flex-wrap items-center justify-between gap-2 border-b border-slate-800 bg-slate-900/70 px-3 py-2">
                        <div className="flex items-center gap-3">
                          <Terminal className="h-3.5 w-3.5 text-cyan-400" />
                          <button
                            type="button"
                            onClick={() => setWizOS('linux_wsl')}
                            className={`border-b-2 py-0.5 font-semibold ${
                              wizOS === 'linux_wsl' ? 'border-cyan-400 text-cyan-300' : 'border-transparent text-slate-400 hover:text-slate-200'
                            }`}
                          >
                            Linux &amp; Windows WSL
                          </button>
                          <button
                            type="button"
                            onClick={() => setWizOS('windows_wcs')}
                            className={`border-b-2 py-0.5 font-semibold ${
                              wizOS === 'windows_wcs' ? 'border-cyan-400 text-cyan-300' : 'border-transparent text-slate-400 hover:text-slate-200'
                            }`}
                          >
                            Windows WCS
                          </button>
                        </div>

                        <div className="flex items-center gap-2">
                          {(wizMethod === 'seaport_agent' || wizMethod === 'edge_agent') && (
                            <button
                              type="button"
                              disabled={mintingToken}
                              onClick={handleMintPreviewToken}
                              className="flex items-center gap-1 rounded border border-amber-500/40 bg-amber-500/10 px-2.5 py-1 text-[11px] font-medium text-amber-200 hover:bg-amber-500/20"
                            >
                              <KeyRound className="h-3 w-3" />
                              {mintingToken ? 'Generating...' : previewJoinToken ? 'Regenerate Token' : 'Generate Join Token'}
                            </button>
                          )}
                          <button
                            type="button"
                            onClick={() => copyText(commandText)}
                            className="flex items-center gap-1.5 rounded border border-slate-700 bg-slate-800 px-2.5 py-1 text-[11px] font-medium text-slate-200 hover:border-cyan-500 hover:text-cyan-300"
                          >
                            {wizCopied ? <CheckCircle2 className="h-3.5 w-3.5 text-emerald-400" /> : <Copy className="h-3.5 w-3.5" />}
                            {wizCopied ? t.endpoints.copied : t.endpoints.copyCommand}
                          </button>
                        </div>
                      </div>

                      <div className="max-h-64 overflow-x-auto p-3 font-mono text-[11px] leading-relaxed">
                        {commandLines.map((line, i) => (
                          <div key={i} className="flex gap-3">
                            <span className="w-5 shrink-0 select-none text-right text-slate-600">{i + 1}</span>
                            <span
                              className={
                                line.trimStart().startsWith('#')
                                  ? 'text-slate-500'
                                  : line.includes('-e ') || line.includes('curl ')
                                  ? 'text-cyan-200'
                                  : 'text-emerald-300'
                              }
                            >
                              {line || ' '}
                            </span>
                          </div>
                        ))}
                      </div>
                    </div>

                    {/* Name & Environment Address */}
                    <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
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
                        <span className="font-semibold text-slate-200">
                          Environment address{wizMethod === 'seaport_agent' || wizMethod === 'edge_agent' ? ' (optional)' : '*'}
                        </span>
                        <input
                          className="seaport-input font-mono"
                          placeholder={
                            wizMethod === 'seaport_agent' || wizMethod === 'edge_agent'
                              ? 'Auto-connect via mTLS tunnel (or host/IP note)'
                              : wizMethod === 'socket'
                              ? 'unix:///var/run/docker.sock'
                              : 'e.g. 10.0.0.10:9001 or tcp://192.168.1.80:2376'
                          }
                          required={wizMethod !== 'socket' && wizMethod !== 'seaport_agent' && wizMethod !== 'edge_agent'}
                          value={wizAddress}
                          onChange={(e) => setWizAddress(e.target.value)}
                        />
                      </label>
                    </div>

                    {/* Expandable More Settings (Group, #tags + inline quick tag, Public URL, TLS, Portainer push) */}
                    <div className="border-t border-slate-800 pt-3">
                      <button
                        type="button"
                        onClick={() => setWizMoreOpen((v) => !v)}
                        className="flex items-center gap-1.5 font-semibold text-slate-300 hover:text-slate-100"
                      >
                        {wizMoreOpen ? <ChevronDown className="h-4 w-4" /> : <ChevronRight className="h-4 w-4" />}
                        {t.endpoints.moreSettings} (Group, #tags, TLS, Portainer Sync)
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
                                placeholder="e.g. https://apps.kingpac-th.com"
                                value={wizPublicURL}
                                onChange={(e) => setWizPublicURL(e.target.value)}
                              />
                            </label>
                          </div>

                          {/* Tags Picker + Quick Add Tag */}
                          <div className="space-y-1.5">
                            <span className="text-slate-300">Tags</span>
                            <div className="flex flex-wrap items-center gap-1.5">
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
                              {wizTags
                                .filter((tn) => !(tagsQ.data || []).some((tg) => tg.name === tn))
                                .map((tn) => (
                                  <button
                                    key={tn}
                                    type="button"
                                    onClick={() => setWizTags((prev) => prev.filter((x) => x !== tn))}
                                    className="rounded-full border border-cyan-500 bg-cyan-500/20 px-2.5 py-0.5 text-cyan-200"
                                  >
                                    #{tn} ×
                                  </button>
                                ))}
                              <div className="flex items-center gap-1">
                                <input
                                  className="seaport-input w-32 py-0.5 text-xs"
                                  placeholder="New #tag..."
                                  value={quickTagInput}
                                  onChange={(e) => setQuickTagInput(e.target.value)}
                                  onKeyDown={(e) => {
                                    if (e.key === 'Enter') {
                                      e.preventDefault();
                                      void handleAddQuickTag();
                                    }
                                  }}
                                />
                                <button
                                  type="button"
                                  onClick={handleAddQuickTag}
                                  className="seaport-btn-secondary px-2 py-0.5 text-xs"
                                >
                                  + Tag
                                </button>
                              </div>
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

              {/* Right 4 Columns: New Environments + Manage Access — CWE-639 RBAC Panel */}
              <div className="space-y-4 lg:col-span-4">
                {/* Panel A: New Environments Session Card */}
                <div className="seaport-card space-y-3 p-5 text-xs">
                  <div className="flex items-center justify-between">
                    <div className="flex items-center gap-2 font-bold text-slate-200">
                      <Plus className="h-4 w-4 text-cyan-400" />
                      {t.endpoints.newEnvironments}
                    </div>
                    <span className="rounded bg-slate-800 px-2 py-0.5 text-[10px] text-slate-400">
                      {wizCreatedList.length} added
                    </span>
                  </div>
                  {wizCreatedList.length === 0 ? (
                    <div className="rounded-lg border border-dashed border-slate-800 p-4 text-center text-slate-500">
                      Newly connected environments in this wizard session will appear here with live status &amp; Join Token commands.
                    </div>
                  ) : (
                    <div className="space-y-3">
                      {wizCreatedList.map((item) => (
                        <div key={item.ep.id} className="space-y-2 rounded-lg border border-slate-800 bg-slate-950 p-3">
                          <div className="flex items-center justify-between">
                            <span className="font-semibold text-cyan-300">{item.ep.name}</span>
                            <span
                              className={`flex items-center gap-1 rounded px-2 py-0.5 text-[10px] ${
                                item.ep.status === 'online'
                                  ? 'bg-emerald-500/15 text-emerald-300'
                                  : 'bg-amber-500/15 text-amber-300'
                              }`}
                            >
                              <span className="h-1.5 w-1.5 rounded-full bg-current" />
                              {item.ep.status}
                            </span>
                          </div>
                          <div className="font-mono text-[11px] text-slate-400">{item.ep.url}</div>
                          {item.commands.join_token && (
                            <div className="space-y-1 rounded border border-amber-500/30 bg-amber-500/10 p-2 font-mono text-[10px] text-amber-200">
                              <div className="flex items-center justify-between font-semibold">
                                <span className="flex items-center gap-1">
                                  <KeyRound className="h-3 w-3" /> One-Time Agent Command ({wizOS === 'windows_wcs' ? 'Windows WCS' : 'Linux/WSL'})
                                </span>
                                <button
                                  type="button"
                                  onClick={() => void copyText(item.commands[wizOS] || item.commands.linux_wsl, item.ep.id)}
                                  className="text-cyan-300 hover:underline"
                                >
                                  {copiedCardId === item.ep.id ? t.endpoints.copied : 'Copy'}
                                </button>
                              </div>
                              <div className="break-all">{item.commands[wizOS] || item.commands.linux_wsl}</div>
                            </div>
                          )}
                        </div>
                      ))}
                    </div>
                  )}
                </div>

                {/* Panel B: Manage Access — CWE-639 RBAC + Envelope Vault Card */}
                {wizPlatform !== 'portainer_sync' && (
                  <div className="seaport-card space-y-3 border-indigo-500/30 p-5 text-xs">
                    <div className="flex items-center gap-2 font-bold text-slate-100">
                      <Shield className="h-4 w-4 text-indigo-400" />
                      Manage Access — CWE-639 RBAC
                    </div>

                    <div className="grid grid-cols-2 gap-2">
                      <div className="flex items-center gap-2 rounded-lg border border-cyan-500/30 bg-cyan-500/10 px-2.5 py-2 text-cyan-200">
                        <KeyRound className="h-3.5 w-3.5 shrink-0" />
                        <span className="font-medium">Endpoint Admin</span>
                      </div>
                      <div className="flex items-center gap-2 rounded-lg border border-emerald-500/30 bg-emerald-500/10 px-2.5 py-2 text-emerald-200">
                        <Wrench className="h-3.5 w-3.5 shrink-0" />
                        <span className="font-medium">Operator</span>
                      </div>
                      <div className="flex items-center gap-2 rounded-lg border border-indigo-500/30 bg-indigo-500/10 px-2.5 py-2 text-indigo-200">
                        <LifeBuoy className="h-3.5 w-3.5 shrink-0" />
                        <span className="font-medium">Helpdesk</span>
                      </div>
                      <div className="flex items-center gap-2 rounded-lg border border-slate-700 bg-slate-900 px-2.5 py-2 text-slate-300">
                        <Eye className="h-3.5 w-3.5 shrink-0" />
                        <span className="font-medium">Read-Only</span>
                      </div>
                    </div>

                    <div className="space-y-1.5 border-t border-slate-800 pt-2">
                      <div className="text-[11px] text-slate-400">
                        Pre-assign initial user access (leave unassigned to inherit Org RBAC):
                      </div>
                      <div className="max-h-36 space-y-1.5 overflow-y-auto">
                        {orgUsers.map((u) => {
                          const entry = wizAccessDraft.find((d) => d.user_id === u.id);
                          return (
                            <div
                              key={u.id}
                              className="flex items-center justify-between gap-2 rounded border border-slate-800 bg-slate-950 px-2.5 py-1.5"
                            >
                              <span className="truncate text-slate-200" title={u.email}>
                                {u.display_name || u.email}
                              </span>
                              <select
                                className="seaport-input w-32 py-0.5 text-[11px]"
                                value={entry?.role || ''}
                                onChange={(e) => {
                                  const role = e.target.value;
                                  setWizAccessDraft((prev) => {
                                    const without = prev.filter((x) => x.user_id !== u.id);
                                    return role ? [...without, { user_id: u.id, role }] : without;
                                  });
                                }}
                              >
                                <option value="">Inherit Org</option>
                                <option value="endpoint_admin">Endpoint Admin</option>
                                <option value="operator">Operator</option>
                                <option value="helpdesk">Helpdesk</option>
                                <option value="read_only">Read-Only</option>
                              </select>
                            </div>
                          );
                        })}
                        {orgUsers.length === 0 && (
                          <div className="text-[11px] text-slate-500">Additional users can be granted access anytime.</div>
                        )}
                      </div>
                    </div>

                    <div className="flex items-center justify-between rounded-lg border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-[11px] text-emerald-300">
                      <span className="flex items-center gap-1.5 font-semibold">
                        <Lock className="h-3.5 w-3.5" /> Envelope Vault AES-256-GCM
                      </span>
                      <span>Active</span>
                    </div>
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
                    <td className="py-2.5 font-semibold text-slate-200">
                      {editingGroupId === g.id ? (
                        <input
                          className="seaport-input py-1 text-xs"
                          value={editGroupName}
                          onChange={(e) => setEditGroupName(e.target.value)}
                        />
                      ) : (
                        g.name
                      )}
                    </td>
                    <td className="text-slate-400">
                      {editingGroupId === g.id ? (
                        <input
                          className="seaport-input py-1 text-xs"
                          value={editGroupDesc}
                          onChange={(e) => setEditGroupDesc(e.target.value)}
                        />
                      ) : (
                        g.description || '-'
                      )}
                    </td>
                    <td>{g.endpoint_count}</td>
                    <td>
                      {g.portainer_conn_id ? (
                        <span className="rounded bg-indigo-500/15 px-1.5 py-0.5 text-[10px] text-indigo-300">Portainer.io</span>
                      ) : (
                        <span className="text-slate-500">Local</span>
                      )}
                    </td>
                    <td className="space-x-2 text-right">
                      {g.name.toLowerCase() !== 'unassigned' && (
                        editingGroupId === g.id ? (
                          <>
                            <button
                              type="button"
                              onClick={() => void saveEditGroup(g.id)}
                              className="text-emerald-400 hover:text-emerald-300"
                            >
                              Save
                            </button>
                            <button
                              type="button"
                              onClick={() => setEditingGroupId('')}
                              className="text-slate-400 hover:text-slate-200"
                            >
                              Cancel
                            </button>
                          </>
                        ) : (
                          <>
                            <button
                              type="button"
                              onClick={() => {
                                setEditingGroupId(g.id);
                                setEditGroupName(g.name);
                                setEditGroupDesc(g.description || '');
                              }}
                              className="text-cyan-400 hover:text-cyan-300"
                              title="Edit group"
                            >
                              <Edit3 className="inline h-3.5 w-3.5" />
                            </button>
                            <button
                              type="button"
                              onClick={async () => {
                                const ok = await confirm({
                                  title: `Delete group "${g.name}"?`,
                                  description: 'Environments inside this group will fall back to Unassigned.',
                                  confirmLabel: 'Delete Group',
                                  tone: 'danger',
                                });
                                if (!ok) return;
                                try {
                                  await apiFetch(`/api/v1/endpoint-groups/${encodeURIComponent(g.id)}?org_id=${encodeURIComponent(orgId)}`, { method: 'DELETE' });
                                  toast.success(`Deleted group "${g.name}".`);
                                  void groupsQ.refetch();
                                  void endpointsQ.refetch();
                                } catch (err) {
                                  toast.error(err instanceof Error ? err.message : String(err));
                                }
                              }}
                              className="text-rose-400 hover:text-rose-300"
                              title="Delete group"
                            >
                              <Trash2 className="inline h-3.5 w-3.5" />
                            </button>
                          </>
                        )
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
                          const ok = await confirm({
                            title: `Delete tag "#${tg.name}"?`,
                            description: 'This tag will be detached from all tagged environments.',
                            confirmLabel: 'Delete Tag',
                            tone: 'danger',
                          });
                          if (!ok) return;
                          try {
                            await apiFetch(`/api/v1/endpoint-tags/${encodeURIComponent(tg.id)}?org_id=${encodeURIComponent(orgId)}`, { method: 'DELETE' });
                            toast.success(`Deleted tag "#${tg.name}".`);
                            void tagsQ.refetch();
                            void endpointsQ.refetch();
                          } catch (err) {
                            toast.error(err instanceof Error ? err.message : String(err));
                          }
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
          <form onSubmit={saveEditModal} className="seaport-card max-h-[90vh] w-full max-w-lg space-y-4 overflow-y-auto p-6 text-xs">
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
            <div className="space-y-2 rounded-lg border border-slate-800 bg-slate-950/70 p-3">
              <div className="flex flex-wrap gap-4">
                <label className="flex items-center gap-2 text-slate-300">
                  <input type="checkbox" checked={editTLS} onChange={(e) => setEditTLS(e.target.checked)} />
                  Connect with TLS (Encrypted in Vault)
                </label>
                {editTLS && (
                  <label className="flex items-center gap-2 text-slate-300">
                    <input type="checkbox" checked={editTLSSkip} onChange={(e) => setEditTLSSkip(e.target.checked)} />
                    Skip TLS server verification
                  </label>
                )}
              </div>
              {editTLS && (
                <div className="grid grid-cols-1 gap-2 pt-1">
                  <textarea
                    className="seaport-input h-14 font-mono text-[11px]"
                    placeholder="New TLS CA Certificate PEM (leave empty to keep existing)"
                    value={editCA}
                    onChange={(e) => setEditCA(e.target.value)}
                  />
                  <textarea
                    className="seaport-input h-14 font-mono text-[11px]"
                    placeholder="New Client Certificate PEM (leave empty to keep existing)"
                    value={editCert}
                    onChange={(e) => setEditCert(e.target.value)}
                  />
                  <textarea
                    className="seaport-input h-14 font-mono text-[11px]"
                    placeholder="New Client Private Key PEM (leave empty to keep existing)"
                    value={editKey}
                    onChange={(e) => setEditKey(e.target.value)}
                  />
                </div>
              )}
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
              {orgUsers.map((u) => {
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
                      className="seaport-input w-44 py-1 text-xs"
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
              {orgUsers.length === 0 && (
                <div className="rounded border border-slate-800 bg-slate-950 p-3 text-slate-400">
                  No users returned yet (Superadmin privileges required to list all organization users).
                </div>
              )}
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
