import { Suspense, lazy, useEffect, useMemo, useRef, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { AlertTriangle, ChevronDown, Copy, Download, FileDown, FileUp, GitCompareArrows, Hammer, History, Play, Plus, RefreshCw, Rocket, RotateCw, Save, Search, Shield, Sparkles, Square, Trash2, X } from 'lucide-react';
import {
  apiFetch,
  type DeploymentItem,
  type DiscoveredStack,
  type EndpointItem,
  type Environment,
  type NodeItem,
  type ResolvedComposeResult,
  type StackFiles,
  type StackItem,
  type StackRevisionItem,
} from '../api/client';
import { useConfirm } from '../components/ConfirmDialog';
import CreateStackPanel, { type StackBuildConfig } from '../components/CreateStackPanel';
import { EditorSkeleton } from '../components/Skeleton';
import { useToast } from '../components/ToastProvider';
import { VirtualizedLogViewer } from '../components/VirtualizedLogViewer';
import { useI18n } from '../i18n';

const MonacoComposeIDE = lazy(() => import('../components/MonacoComposeIDE'));
const TopologyGraph = lazy(() => import('../components/TopologyGraph'));

interface Props {
  orgId?: string;
  envId: string;
  projectSlug: string;
  activeEndpoint?: EndpointItem | null;
  initialStackId?: string;
}

const EMPTY_TOPOLOGY = { nodes: [], edges: [] };

interface DiffLine {
  kind: 'same' | 'add' | 'del';
  text: string;
}

function computeRevisionDiff(revYAML: string, currentYAML: string): { lines: DiffLine[]; added: number; removed: number } {
  const a = revYAML.split(/\r?\n/);
  const b = currentYAML.split(/\r?\n/);
  const m = a.length;
  const n = b.length;
  // Use simple LCS DP for typical compose manifests (capped to avoid quadratic blowup on huge files).
  if (m * n > 40000) {
    const out: DiffLine[] = [];
    const maxLen = Math.max(m, n);
    let added = 0;
    let removed = 0;
    for (let i = 0; i < maxLen; i++) {
      if (i < m && i < n && a[i] === b[i]) {
        out.push({ kind: 'same', text: a[i] });
      } else {
        if (i < m) {
          out.push({ kind: 'del', text: a[i] });
          removed++;
        }
        if (i < n) {
          out.push({ kind: 'add', text: b[i] });
          added++;
        }
      }
    }
    return { lines: out, added, removed };
  }
  const dp: number[][] = Array.from({ length: m + 1 }, () => new Array(n + 1).fill(0));
  for (let i = m - 1; i >= 0; i--) {
    for (let j = n - 1; j >= 0; j--) {
      dp[i][j] = a[i] === b[j] ? 1 + dp[i + 1][j + 1] : Math.max(dp[i + 1][j], dp[i][j + 1]);
    }
  }
  const out: DiffLine[] = [];
  let i = 0;
  let j = 0;
  let added = 0;
  let removed = 0;
  while (i < m && j < n) {
    if (a[i] === b[j]) {
      out.push({ kind: 'same', text: a[i] });
      i++;
      j++;
    } else if (dp[i + 1][j] >= dp[i][j + 1]) {
      out.push({ kind: 'del', text: a[i] });
      removed++;
      i++;
    } else {
      out.push({ kind: 'add', text: b[j] });
      added++;
      j++;
    }
  }
  while (i < m) {
    out.push({ kind: 'del', text: a[i++] });
    removed++;
  }
  while (j < n) {
    out.push({ kind: 'add', text: b[j++] });
    added++;
  }
  return { lines: out, added, removed };
}

export function StacksPage({ orgId = '', envId, projectSlug, activeEndpoint = null, initialStackId }: Props) {
  const { t, locale } = useI18n();
  const isTH = locale === 'th';
  const toast = useToast();
  const confirm = useConfirm();
  const epId = activeEndpoint?.id || '';
  const discoverQS = new URLSearchParams();
  if (orgId) discoverQS.set('org_id', orgId);
  if (epId) discoverQS.set('endpoint_id', epId);

  const stacksQS = new URLSearchParams();
  if (envId) stacksQS.set('env_id', envId);
  if (orgId) stacksQS.set('org_id', orgId);
  const stacksPath = stacksQS.toString() ? `/api/v1/stacks?${stacksQS.toString()}` : '/api/v1/stacks';
  const nodesPath = orgId ? `/api/v1/nodes?org_id=${encodeURIComponent(orgId)}` : '/api/v1/nodes';

  const stacksQ = useQuery({ queryKey: ['stacks', orgId, envId], queryFn: () => apiFetch<StackItem[]>(stacksPath) });
  const discoverQ = useQuery({
    queryKey: ['stacks_discover', orgId, epId],
    queryFn: () => apiFetch<{ discovered_stacks?: DiscoveredStack[] }>(`/api/v1/stacks/discover?${discoverQS.toString()}`),
  });
  const nodesQ = useQuery({ queryKey: ['nodes', orgId], queryFn: () => apiFetch<NodeItem[]>(nodesPath) });
  const allEnvsQ = useQuery({ queryKey: ['all_environments'], queryFn: () => apiFetch<Environment[]>('/api/v1/environments') });

  const [selectedId, setSelectedId] = useState(initialStackId || '');
  const [tab, setTab] = useState<'editor' | 'resolved' | 'topology' | 'logs' | 'deployments' | 'revisions'>('editor');
  const [composeYAML, setComposeYAML] = useState('');
  const [dotEnv, setDotEnv] = useState('');
  const [composeFilename, setComposeFilename] = useState('compose.yaml');
  const [savedSnapshot, setSavedSnapshot] = useState({ composeYAML: '', dotEnv: '' });
  const [resolved, setResolved] = useState<ResolvedComposeResult | null>(null);
  const [lintFindings, setLintFindings] = useState<Array<{ severity: string; service: string; rule: string; message: string }>>([]);
  const [readError, setReadError] = useState('');
  const [buildConfig, setBuildConfig] = useState<StackBuildConfig | null>(null);
  const [loadingFiles, setLoadingFiles] = useState(false);
  const [editorLayout, setEditorLayout] = useState<'split' | 'yaml' | 'env'>('split');
  const [stackSearch, setStackSearch] = useState('');
  const [stackStatusFilter, setStackStatusFilter] = useState<'all' | 'running' | 'stopped'>('all');
  const [stackSort, setStackSort] = useState<'name' | 'updated' | 'status'>('name');
  const [toolsOpen, setToolsOpen] = useState(false);
  const toolsRef = useRef<HTMLDivElement | null>(null);

  // Zone 3 Build trigger form
  const [buildTool, setBuildTool] = useState<'dockerfile' | 'railpack' | 'compose'>('dockerfile');
  const [buildTag, setBuildTag] = useState('');
  const [buildPush, setBuildPush] = useState(false);
  const [buildScan, setBuildScan] = useState(true);
  const [buildNodeId, setBuildNodeId] = useState('');

  // Create modal
  const [creating, setCreating] = useState(false);
  const [newNodeId, setNewNodeId] = useState('local-node');

  const stacks = stacksQ.data || [];
  const externalStacks = (discoverQ.data?.discovered_stacks || []).filter((d) => !d.managed);
  const activeStack = stacks.find((s) => s.id === selectedId) || stacks[0];
  const isDirty =
    !!activeStack &&
    !loadingFiles &&
    !readError &&
    (composeYAML !== savedSnapshot.composeYAML || dotEnv !== savedSnapshot.dotEnv);

  const filteredStacks = useMemo(() => {
    const q = stackSearch.trim().toLowerCase();
    const list = stacks.filter((st) => {
      const normalized = (st.status || '').toLowerCase();
      if (stackStatusFilter === 'running' && normalized !== 'running') return false;
      if (stackStatusFilter === 'stopped' && normalized === 'running') return false;
      if (!q) return true;
      return (
        st.name.toLowerCase().includes(q) ||
        st.project_slug.toLowerCase().includes(q) ||
        (st.disk_path || '').toLowerCase().includes(q) ||
        normalized.includes(q)
      );
    });
    const sorted = [...list];
    sorted.sort((a, b) => {
      if (stackSort === 'status') {
        const cmp = (a.status || '').localeCompare(b.status || '');
        return cmp !== 0 ? cmp : a.name.localeCompare(b.name);
      }
      if (stackSort === 'updated') {
        return (Number(b.updated_at) || 0) - (Number(a.updated_at) || 0);
      }
      return a.name.localeCompare(b.name);
    });
    return sorted;
  }, [stacks, stackSearch, stackStatusFilter, stackSort]);

  const [diagReport, setDiagReport] = useState<import('../api/client').DiagnosticsReport | null>(null);
  const [diagLoading, setDiagLoading] = useState(false);

  // Promote / Clone modal (v1.7)
  const [showClone, setShowClone] = useState(false);
  const [cloneName, setCloneName] = useState('');
  const [cloneEnvId, setCloneEnvId] = useState('');
  const [cloneNodeId, setCloneNodeId] = useState('');
  const [cloneIncludeEnv, setCloneIncludeEnv] = useState(false);
  const [cloning, setCloning] = useState(false);

  // Import Bundle modal & File-First Disk Drift (v1.8)
  const [showImport, setShowImport] = useState(false);
  const [importJSON, setImportJSON] = useState('');
  const [importName, setImportName] = useState('');
  const [importNodeId, setImportNodeId] = useState('local-node');
  const [importEnvSecrets, setImportEnvSecrets] = useState(false);
  const [importing, setImporting] = useState(false);
  const [driftReport, setDriftReport] = useState<{
    reachable: boolean;
    drifted: boolean;
    compose_drifted?: boolean;
    env_drifted?: boolean;
    has_revision?: boolean;
    latest_revision_num?: number;
    compose_filename?: string;
    disk_compose_yaml?: string;
    revision_compose_yaml?: string;
    error?: string;
  } | null>(null);
  const [driftLoading, setDriftLoading] = useState(false);
  const [syncingDisk, setSyncingDisk] = useState(false);

  // Fleet Bulk Operations (v1.9)
  const [selectedBulkIds, setSelectedBulkIds] = useState<string[]>([]);
  const [bulkRunning, setBulkRunning] = useState(false);

  useEffect(() => {
    if (initialStackId) {
      setSelectedId(initialStackId);
    }
  }, [initialStackId]);

  useEffect(() => {
    const firstNode = nodesQ.data?.[0]?.id;
    if (!firstNode) return;
    const valid = (id: string) => nodesQ.data!.some((n) => n.id === id);
    if (!newNodeId || !valid(newNodeId)) setNewNodeId(firstNode);
    if (!importNodeId || !valid(importNodeId)) setImportNodeId(firstNode);
  }, [nodesQ.data, newNodeId, importNodeId]);

  useEffect(() => {
    setSelectedBulkIds((prev) => {
      if (prev.length === 0) return prev;
      const validIds = new Set((stacksQ.data || []).map((s) => s.id));
      const next = prev.filter((id) => validIds.has(id));
      return next.length === prev.length ? prev : next;
    });
  }, [stacksQ.data]);

  const deploymentsQ = useQuery({
    queryKey: ['stack_deployments', activeStack?.id],
    queryFn: () => apiFetch<DeploymentItem[]>(`/api/v1/stacks/${encodeURIComponent(activeStack!.id)}/deployments`),
    enabled: !!activeStack?.id && tab === 'deployments',
  });
  const revisionsQ = useQuery({
    queryKey: ['stack_revisions', activeStack?.id],
    queryFn: () => apiFetch<StackRevisionItem[]>(`/api/v1/stacks/${encodeURIComponent(activeStack!.id)}/revisions`),
    enabled: !!activeStack?.id && tab === 'revisions',
  });

  async function handleSelectStack(nextId: string) {
    if (nextId === activeStack?.id) return;
    if (isDirty) {
      const ok = await confirm({
        title: isTH ? 'มีไฟล์ที่ยังไม่บันทึก' : 'Discard unsaved edits?',
        description: isTH
          ? `คุณแก้ไขไฟล์ของ "${activeStack?.name}" ค้างไว้ ต้องการเปลี่ยนไป Stack อื่นโดยไม่บันทึกหรือไม่?`
          : `You have unsaved changes in "${activeStack?.name}". Switch stack and discard unsaved edits?`,
        confirmLabel: isTH ? 'ทิ้งการแก้ไข' : 'Discard & Switch',
        cancelLabel: isTH ? 'แก้ไขต่อ' : 'Keep Editing',
        tone: 'warning',
      });
      if (!ok) return;
    }
    setSelectedId(nextId);
  }

  async function handleRestoreRevision(rev: StackRevisionItem) {
    if (!activeStack) return;
    const ok = await confirm({
      title: isTH ? `กู้คืน Revision #${rev.revision_num}` : `Restore Revision #${rev.revision_num}`,
      description: isTH
        ? `ต้องการกู้คืน Stack "${activeStack.name}" กลับไปที่ Revision #${rev.revision_num}? ระบบจะเขียนไฟล์ compose ลงดิสก์ผ่าน os.OpenRoot`
        : `Restore stack "${activeStack.name}" to revision #${rev.revision_num}? This overwrites compose files on disk cleanly via os.OpenRoot.`,
      confirmLabel: isTH ? 'กู้คืนไฟล์' : 'Restore Revision',
      tone: 'warning',
    });
    if (!ok) return;
    try {
      const res = await apiFetch<{ status: string; restored_num: number; revision_num: number }>(
        `/api/v1/stacks/${encodeURIComponent(activeStack.id)}/revisions/${encodeURIComponent(rev.id)}/restore`,
        { method: 'POST' }
      );
      const data = await apiFetch<{ stack: StackItem; files: StackFiles; read_error?: string }>(
        `/api/v1/stacks/${encodeURIComponent(activeStack.id)}`
      );
      const nextYaml = data.files?.compose_yaml || '';
      const nextEnv = data.files?.dot_env || '';
      setComposeFilename(data.files?.compose_filename || 'compose.yaml');
      setComposeYAML(nextYaml);
      setDotEnv(nextEnv);
      setSavedSnapshot({ composeYAML: nextYaml, dotEnv: nextEnv });
      setReadError(data.read_error || '');
      toast.success(`Restored revision #${res.restored_num} (recorded as revision #${res.revision_num}).`);
      void revisionsQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to restore revision');
    }
  }

  function openClonePanel() {
    if (!activeStack) return;
    setCloneName(`${activeStack.name}-copy`);
    const envs = allEnvsQ.data || [];
    const altEnv = envs.find((e) => e.id !== activeStack.env_id);
    setCloneEnvId(altEnv?.id || activeStack.env_id);
    setCloneNodeId(activeStack.node_id);
    setCloneIncludeEnv(false);
    setShowClone((v) => !v);
  }

  async function handleCloneStack(e: React.FormEvent) {
    e.preventDefault();
    if (!activeStack) return;
    setCloning(true);
    try {
      const cloned = await apiFetch<StackItem>(`/api/v1/stacks/${activeStack.id}/clone`, {
        method: 'POST',
        body: JSON.stringify({
          target_env_id: cloneEnvId || activeStack.env_id,
          target_node_id: cloneNodeId || activeStack.node_id,
          new_name: cloneName.trim(),
          include_dot_env: cloneIncludeEnv,
        }),
      });
      setShowClone(false);
      await stacksQ.refetch();
      if (cloned.env_id === envId) {
        setSelectedId(cloned.id);
      }
      toast.success(`Stack "${activeStack.name}" promoted/cloned as "${cloned.name}" (${cloned.disk_path}).`);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to clone stack');
    } finally {
      setCloning(false);
    }
  }

  async function handleExportBundle(includeEnv = false) {
    if (!activeStack) return;
    try {
      const bundle = await apiFetch<Record<string, unknown>>(
        `/api/v1/stacks/${activeStack.id}/export?include_env=${includeEnv ? 'true' : 'false'}`,
      );
      const blob = new Blob([JSON.stringify(bundle, null, 2)], { type: 'application/json' });
      const url = URL.createObjectURL(blob);
      const a = document.createElement('a');
      a.href = url;
      a.download = `stack-${activeStack.name}.json`;
      document.body.appendChild(a);
      a.click();
      a.remove();
      URL.revokeObjectURL(url);
      toast.success(`Exported portable bundle stack-${activeStack.name}.json${includeEnv ? ' (with .env)' : ' (.env stripped)'}.`);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to export stack bundle');
    }
  }

  function handleImportFile(e: React.ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    if (!file) return;
    const reader = new FileReader();
    reader.onload = () => {
      if (typeof reader.result === 'string') {
        setImportJSON(reader.result);
      }
    };
    reader.readAsText(file);
  }

  async function handleImportBundle(e: React.FormEvent) {
    e.preventDefault();
    let parsed: Record<string, unknown>;
    try {
      parsed = JSON.parse(importJSON) as Record<string, unknown>;
    } catch {
      toast.error('Invalid bundle JSON.');
      return;
    }
    setImporting(true);
    try {
      const created = await apiFetch<StackItem>('/api/v1/stacks/import', {
        method: 'POST',
        body: JSON.stringify({
          target_env_id: envId,
          target_node_id: importNodeId || 'local-node',
          project_slug: (typeof parsed.project_slug === 'string' && parsed.project_slug) || projectSlug || 'default',
          new_name: importName.trim() || (typeof parsed.stack_name === 'string' ? parsed.stack_name : ''),
          stack_name: typeof parsed.stack_name === 'string' ? parsed.stack_name : '',
          compose_filename: typeof parsed.compose_filename === 'string' ? parsed.compose_filename : 'compose.yaml',
          compose_yaml: typeof parsed.compose_yaml === 'string' ? parsed.compose_yaml : '',
          dot_env: typeof parsed.dot_env === 'string' ? parsed.dot_env : '',
          import_dot_env: importEnvSecrets,
          proxy_driver: typeof parsed.proxy_driver === 'string' ? parsed.proxy_driver : 'caddy',
          rollout_strategy: typeof parsed.rollout_strategy === 'string' ? parsed.rollout_strategy : 'zero_downtime',
        }),
      });
      setShowImport(false);
      setImportJSON('');
      setImportName('');
      setImportEnvSecrets(false);
      await stacksQ.refetch();
      setSelectedId(created.id);
      toast.success(`Imported portable bundle as "${created.name}" (${created.disk_path}).`);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to import stack bundle');
    } finally {
      setImporting(false);
    }
  }

  async function handleCheckDrift() {
    if (!activeStack) return;
    setDriftLoading(true);
    try {
      const res = await apiFetch<{
        reachable: boolean;
        drifted: boolean;
        compose_drifted?: boolean;
        env_drifted?: boolean;
        has_revision?: boolean;
        latest_revision_num?: number;
        compose_filename?: string;
        disk_compose_yaml?: string;
        revision_compose_yaml?: string;
        error?: string;
      }>(`/api/v1/stacks/${encodeURIComponent(activeStack.id)}/drift`);
      setDriftReport(res);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to check disk drift');
    } finally {
      setDriftLoading(false);
    }
  }

  async function handleSyncDisk() {
    if (!activeStack) return;
    setSyncingDisk(true);
    try {
      const res = await apiFetch<{ synced: boolean; revision_num: number; compose_filename: string }>(
        `/api/v1/stacks/${encodeURIComponent(activeStack.id)}/sync-disk`,
        { method: 'POST' },
      );
      const data = await apiFetch<{ stack: StackItem; files: StackFiles; read_error?: string }>(
        `/api/v1/stacks/${encodeURIComponent(activeStack.id)}`,
      );
      const nextYaml = data.files?.compose_yaml || '';
      const nextEnv = data.files?.dot_env || '';
      setComposeFilename(data.files?.compose_filename || 'compose.yaml');
      setComposeYAML(nextYaml);
      setDotEnv(nextEnv);
      setSavedSnapshot({ composeYAML: nextYaml, dotEnv: nextEnv });
      setReadError(data.read_error || '');
      toast.success(`Synced external disk edits into revision #${res.revision_num}.`);
      setDriftReport({ reachable: true, drifted: false, latest_revision_num: res.revision_num });
      void revisionsQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to sync disk edits');
    } finally {
      setSyncingDisk(false);
    }
  }

  function toggleBulkSelect(id: string) {
    setSelectedBulkIds((prev) => (prev.includes(id) ? prev.filter((x) => x !== id) : [...prev, id]));
  }

  function selectAllBulk() {
    if (selectedBulkIds.length === stacks.length && stacks.length > 0) {
      setSelectedBulkIds([]);
    } else {
      setSelectedBulkIds(stacks.map((s) => s.id));
    }
  }

  async function handleBulkAction(action: 'up' | 'down' | 'pull' | 'restart' | 'rollout') {
    if (selectedBulkIds.length === 0) return;
    if (action === 'down') {
      const ok = await confirm({
        title: isTH ? `หยุด ${selectedBulkIds.length} Stack แบบกลุ่ม (Down)` : `Bring Down ${selectedBulkIds.length} Stack(s)?`,
        description: isTH
          ? `การสั่ง Down จะหยุดและลบ Container ของ ${selectedBulkIds.length} Stack ที่เลือกไว้`
          : `Running "down" will stop and remove containers for the ${selectedBulkIds.length} selected stack(s).`,
        confirmLabel: 'Run Bulk Down',
        tone: 'danger',
      });
      if (!ok) return;
    }
    setBulkRunning(true);
    try {
      const res = await apiFetch<{
        action: string;
        enqueued: Array<{ stack_id: string; stack_name: string; job_id: string }>;
        skipped: Array<{ stack_id: string; stack_name?: string; reason: string }>;
      }>('/api/v1/stacks/bulk-action', {
        method: 'POST',
        body: JSON.stringify({ stack_ids: selectedBulkIds, action }),
      });
      const skipNote = res.skipped.length > 0 ? ` (${res.skipped.length} skipped)` : '';
      toast.success(`Bulk "${action}": queued ${res.enqueued.length} job(s)${skipNote}.`);
      setSelectedBulkIds([]);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : `Bulk ${action} failed`);
    } finally {
      setBulkRunning(false);
    }
  }

  useEffect(() => {
    if (!selectedId && stacks.length > 0) {
      setSelectedId(stacks[0].id);
    }
  }, [stacks, selectedId]);

  useEffect(() => {
    if (!activeStack) {
      setComposeYAML('');
      setDotEnv('');
      setSavedSnapshot({ composeYAML: '', dotEnv: '' });
      setReadError('');
      return;
    }
    const ac = new AbortController();
    setLoadingFiles(true);
    setReadError('');
    setResolved(null);
    setLintFindings([]);
    setDiagReport(null);
    setDriftReport(null);
    void (async () => {
      try {
        const data = await apiFetch<{ stack: StackItem; files: StackFiles; read_error?: string; build_config?: StackBuildConfig }>(
          `/api/v1/stacks/${encodeURIComponent(activeStack.id)}`,
          { signal: ac.signal }
        );
        if (ac.signal.aborted) return;
        setBuildConfig(data.build_config || null);
        const nextYaml = data.files?.compose_yaml || '';
        const nextEnv = data.files?.dot_env || '';
        setComposeFilename(data.files?.compose_filename || 'compose.yaml');
        setComposeYAML(nextYaml);
        setDotEnv(nextEnv);
        setSavedSnapshot({ composeYAML: nextYaml, dotEnv: nextEnv });
        setReadError(data.read_error || '');
      } catch (err) {
        if (ac.signal.aborted) return;
        toast.error(err instanceof Error ? err.message : 'Failed to load stack files');
      } finally {
        if (!ac.signal.aborted) setLoadingFiles(false);
      }
    })();
    return () => {
      ac.abort();
    };
  }, [activeStack?.id]);

  async function handleCreated(created: StackItem, jobId?: string, deployError?: string) {
    setCreating(false);
    await stacksQ.refetch();
    setSelectedId(created.id);
    if (deployError) {
      toast.error(`Created stack "${created.name}", but the deploy was not queued: ${deployError}`);
      return;
    }
    toast.success(
      jobId
        ? `Created stack "${created.name}" and queued deploy job ${jobId.slice(0, 8)}.`
        : `Created stack "${created.name}".`
    );
  }

  async function handleSave(): Promise<boolean> {
    if (!activeStack || readError || loadingFiles) return false;
    try {
      await apiFetch(`/api/v1/stacks/${encodeURIComponent(activeStack.id)}`, {
        method: 'PUT',
        body: JSON.stringify({
          files: {
            compose_filename: composeFilename,
            compose_yaml: composeYAML,
            dot_env: dotEnv,
          },
        }),
      });
      setSavedSnapshot({ composeYAML, dotEnv });
      toast.success('Saved to File-First disk root (/opt/stacks) safely via os.OpenRoot.');
      return true;
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to save stack files');
      return false;
    }
  }

  const saveRef = useRef<() => Promise<boolean>>(handleSave);
  saveRef.current = handleSave;

  useEffect(() => {
    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 's') {
        if (activeStack?.id && tab === 'editor') {
          e.preventDefault();
          void saveRef.current();
        }
      } else if (e.key === 'Escape') {
        setToolsOpen(false);
        setCreating(false);
        setShowImport(false);
        setShowClone(false);
      }
    };
    const onPointerDown = (e: MouseEvent) => {
      if (toolsRef.current && e.target instanceof Node && !toolsRef.current.contains(e.target)) {
        setToolsOpen(false);
      }
    };
    window.addEventListener('keydown', onKeyDown);
    window.addEventListener('mousedown', onPointerDown);
    return () => {
      window.removeEventListener('keydown', onKeyDown);
      window.removeEventListener('mousedown', onPointerDown);
    };
  }, [activeStack?.id, tab]);

  async function handleResolve() {
    if (!activeStack || readError || loadingFiles) return;
    try {
      const saved = await handleSave();
      if (!saved) return;
      const res = await apiFetch<ResolvedComposeResult>(`/api/v1/stacks/${encodeURIComponent(activeStack.id)}/resolved`, { method: 'POST' });
      setResolved(res);
      setTab('resolved');
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to resolve compose configuration');
    }
  }

  async function handleLint() {
    try {
      const res = await apiFetch<{ findings: typeof lintFindings }>('/api/v1/security/lint', {
        method: 'POST',
        body: JSON.stringify({ compose_yaml: composeYAML }),
      });
      setLintFindings(res.findings || []);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Security lint failed');
    }
  }

  async function handleSmartDiagnose() {
    if (!activeStack) return;
    setDiagLoading(true);
    try {
      const report = await apiFetch<import('../api/client').DiagnosticsReport>('/api/v1/diagnostics/analyze', {
        method: 'POST',
        body: JSON.stringify({
          stack_id: activeStack.id,
          compose_yaml: composeYAML,
        }),
      });
      setDiagReport(report);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Smart diagnostics failed');
    } finally {
      setDiagLoading(false);
    }
  }

  async function handleAction(action: 'up' | 'down' | 'pull' | 'restart' | 'rollout') {
    if (!activeStack) return;
    if (action === 'down') {
      const ok = await confirm({
        title: isTH ? `หยุด Stack "${activeStack.name}"?` : `Bring down "${activeStack.name}"?`,
        description: isTH
          ? 'การสั่ง compose down จะหยุดและลบ Container ของ Stack นี้ (Volume ถาวรยังคงอยู่)'
          : 'Running compose down stops and removes containers for this stack (named volumes are preserved).',
        confirmLabel: 'Down Stack',
        tone: 'danger',
      });
      if (!ok) return;
    }
    try {
      const job = await apiFetch<{ id: string }>(`/api/v1/stacks/${encodeURIComponent(activeStack.id)}/action`, {
        method: 'POST',
        body: JSON.stringify({ action }),
      });
      toast.success(`Enqueued ${action} job (${job.id}).`);
      setTab('logs');
    } catch (err) {
      toast.error(err instanceof Error ? err.message : `Failed to run ${action}`);
    }
  }

  async function handleAdoptOne(ds: DiscoveredStack) {
    try {
      const adopted = await apiFetch<StackItem>('/api/v1/stacks/adopt-cli', {
        method: 'POST',
        body: JSON.stringify({
          env_id: envId,
          node_id: activeEndpoint?.node_id || 'local-node',
          endpoint_id: epId,
          project_slug: projectSlug || 'default',
          name: ds.name,
          disk_path: ds.disk_path || '',
          config_files: ds.config_files || '',
          portainer_conn_id: ds.portainer_conn_id || '',
          portainer_stack_id: ds.portainer_stack_id || 0,
        }),
      });
      toast.success(`Adopted "${ds.name}" into /opt/stacks without stopping containers.`);
      await stacksQ.refetch();
      await discoverQ.refetch();
      setSelectedId(adopted.id);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : `Failed to adopt "${ds.name}"`);
    }
  }

  async function handleAdoptAll() {
    try {
      const res = await apiFetch<{ adopted: number }>('/api/v1/stacks/adopt-all', {
        method: 'POST',
        body: JSON.stringify({
          org_id: orgId,
          env_id: envId,
          endpoint_id: epId,
          project_slug: projectSlug || 'default',
        }),
      });
      toast.success(`Adopted ${res.adopted} external stack(s) into File-First (/opt/stacks).`);
      await stacksQ.refetch();
      await discoverQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to adopt all stacks');
    }
  }

  async function handleBuildSubmit(e: React.FormEvent) {
    e.preventDefault();
    if (!activeStack) return;
    try {
      const job = await apiFetch<{ id: string }>(`/api/v1/stacks/${encodeURIComponent(activeStack.id)}/build`, {
        method: 'POST',
        body: JSON.stringify({
          builder: buildTool,
          image_tag: buildTag.trim() || `seaport/${activeStack.name}:latest`,
          push: buildPush,
          scan_after: buildScan,
          build_node_id: buildNodeId,
        }),
      });
      toast.success(`Enqueued ${buildTool} build job (${job.id}).`);
      void deploymentsQ.refetch();
      setTab('logs');
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to trigger build');
    }
  }

  async function handleDelete() {
    if (!activeStack) return;
    const ok = await confirm({
      title: isTH ? `ลบ Stack "${activeStack.name}"?` : `Delete "${activeStack.project_slug}/${activeStack.name}"?`,
      description: isTH
        ? 'การลบ Stack จะลบไฟล์ Compose ของ Stack ที่จัดการอยู่ออกจากดิสก์ถาวร'
        : 'This removes the managed stack files on disk permanently.',
      confirmLabel: t.stacks.delete || 'Delete Stack',
      tone: 'danger',
    });
    if (!ok) return;
    try {
      await apiFetch(`/api/v1/stacks/${encodeURIComponent(activeStack.id)}`, { method: 'DELETE' });
      setSelectedId('');
      toast.success(`Deleted stack "${activeStack.name}".`);
      await stacksQ.refetch();
    } catch (err) {
      toast.error(err instanceof Error ? err.message : 'Failed to delete stack');
    }
  }

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h2 className="text-xl font-bold">{t.stacks.title}</h2>
        <div className="flex flex-wrap gap-2">
          <button type="button" onClick={() => setShowImport((v) => !v)} className="seaport-btn-secondary">
            <FileUp className="h-4 w-4" /> Import Bundle
          </button>
          <button type="button" onClick={() => setCreating(true)} className="seaport-btn-primary">
            <Plus className="h-4 w-4" /> {t.stacks.newStack}
          </button>
        </div>
      </div>

      {creating && (
        <CreateStackPanel
          envId={envId}
          projectSlug={projectSlug}
          orgId={orgId}
          nodes={nodesQ.data || []}
          defaultNodeId={newNodeId}
          onCancel={() => setCreating(false)}
          onCreated={(st, jobId, deployError) => void handleCreated(st, jobId, deployError)}
        />
      )}

      {showImport && (
        <form onSubmit={handleImportBundle} className="seaport-card space-y-3 border border-cyan-500/30 p-4 text-xs">
          <div className="flex items-center justify-between">
            <span className="font-semibold text-cyan-200">Import Portable Stack Bundle (`stack-*.json`)</span>
            <button type="button" onClick={() => setShowImport(false)} className="text-slate-400 hover:text-slate-200">Close</button>
          </div>
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-4">
            <div>
              <label className="mb-1 block text-[11px] text-slate-400">Load `.json` file</label>
              <input type="file" accept=".json,application/json" onChange={handleImportFile} className="block w-full text-[11px] text-slate-300" />
            </div>
            <div>
              <label className="mb-1 block text-[11px] text-slate-400">Override Stack Name (optional)</label>
              <input className="seaport-input w-full" placeholder="Uses bundle stack_name if blank" value={importName} onChange={(e) => setImportName(e.target.value)} />
            </div>
            <div>
              <label className="mb-1 block text-[11px] text-slate-400">Target Node</label>
              <select className="seaport-input w-full" value={importNodeId} onChange={(e) => setImportNodeId(e.target.value)}>
                {(nodesQ.data || []).map((n) => (
                  <option key={n.id} value={n.id} disabled={n.status === 'maintenance'}>
                    {n.name} ({n.status})
                  </option>
                ))}
              </select>
            </div>
            <label className="flex items-center gap-2 pt-5 text-[11px] text-slate-300">
              <input type="checkbox" checked={importEnvSecrets} onChange={(e) => setImportEnvSecrets(e.target.checked)} className="rounded border-slate-700" />
              <span>Import `.env` secrets</span>
            </label>
          </div>
          <textarea
            rows={4}
            required
            className="seaport-input w-full font-mono text-[11px]"
            placeholder='Paste portable stack JSON exported from Compose Seaport...'
            value={importJSON}
            onChange={(e) => setImportJSON(e.target.value)}
          />
          <div className="flex justify-end gap-2">
            <button type="submit" disabled={importing || !envId} className="seaport-btn-primary disabled:opacity-50">
              {importing ? 'Importing...' : 'Import Stack'}
            </button>
          </div>
        </form>
      )}

      <div className="grid grid-cols-1 gap-4 lg:grid-cols-12">
        <div className="seaport-card space-y-4 p-3 lg:col-span-3">
          <div>
            <div className="mb-2 flex items-center justify-between text-xs">
              <span className="font-semibold uppercase text-slate-400">Managed File-First ({stacks.length})</span>
              {stacks.length > 0 && (
                <button type="button" onClick={selectAllBulk} className="text-[11px] text-cyan-300 hover:text-cyan-200 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-cyan-400/60">
                  {selectedBulkIds.length === stacks.length ? 'Clear' : 'Select All'}
                </button>
              )}
            </div>
            <div className="mb-2 space-y-1.5">
              <div className="relative">
                <Search className="pointer-events-none absolute left-2.5 top-2 h-3.5 w-3.5 text-slate-400" />
                <input
                  data-seaport-search
                  type="text"
                  value={stackSearch}
                  onChange={(e) => setStackSearch(e.target.value)}
                  placeholder={isTH ? 'ค้นหา Stack...' : 'Filter stacks...'}
                  className="seaport-input w-full pl-8 pr-7 py-1 text-xs"
                />
                {stackSearch && (
                  <button
                    type="button"
                    onClick={() => setStackSearch('')}
                    className="absolute right-2 top-1.5 text-slate-400 hover:text-slate-200"
                    aria-label="Clear search"
                  >
                    <X className="h-3.5 w-3.5" />
                  </button>
                )}
              </div>
              <div className="flex items-center justify-between gap-1.5 text-[10px]">
                <div className="flex rounded border border-slate-800 bg-slate-950/70 p-0.5">
                  {(['all', 'running', 'stopped'] as const).map((f) => (
                    <button
                      key={f}
                      type="button"
                      onClick={() => setStackStatusFilter(f)}
                      className={`rounded px-1.5 py-0.5 capitalize transition ${
                        stackStatusFilter === f ? 'bg-cyan-500/20 text-cyan-200' : 'text-slate-400 hover:text-slate-200'
                      }`}
                    >
                      {f}
                    </button>
                  ))}
                </div>
                <select
                  aria-label="Sort stacks"
                  value={stackSort}
                  onChange={(e) => setStackSort(e.target.value as 'name' | 'updated' | 'status')}
                  className="rounded border border-slate-800 bg-slate-950/80 px-1.5 py-0.5 text-[10px] text-slate-300"
                >
                  <option value="name">Sort: Name</option>
                  <option value="status">Sort: Status</option>
                  <option value="updated">Sort: Updated</option>
                </select>
              </div>
            </div>
            {selectedBulkIds.length > 0 && (
              <div className="mb-2 space-y-1.5 rounded-lg border border-cyan-500/30 bg-cyan-500/10 p-2 text-[11px]">
                <div className="font-semibold text-cyan-200">Bulk Actions ({selectedBulkIds.length})</div>
                <div className="flex flex-wrap gap-1">
                  {(['pull', 'restart', 'rollout', 'up', 'down'] as const).map((act) => (
                    <button
                      key={act}
                      type="button"
                      disabled={bulkRunning}
                      onClick={() => void handleBulkAction(act)}
                      className={`rounded border px-2 py-0.5 font-medium capitalize disabled:opacity-50 ${
                        act === 'down'
                          ? 'border-rose-500/40 bg-rose-950/40 text-rose-200 hover:border-rose-400'
                          : 'border-slate-700 bg-slate-900 text-slate-200 hover:border-cyan-500/60'
                      }`}
                    >
                      {act}
                    </button>
                  ))}
                </div>
              </div>
            )}
            <div className="space-y-1.5">
              {filteredStacks.map((st) => {
                const isRunning = (st.status || '').toLowerCase() === 'running';
                const statusBadgeCls = isRunning
                  ? 'border border-emerald-500/30 bg-emerald-500/15 text-emerald-300'
                  : (st.status || '').toLowerCase() === 'error'
                  ? 'border border-rose-500/30 bg-rose-500/15 text-rose-300'
                  : 'border border-slate-700 bg-slate-800 text-slate-300';
                return (
                  <div
                    key={st.id}
                    className={`flex items-start gap-2 rounded-lg border px-2.5 py-2 text-xs transition ${
                      activeStack?.id === st.id
                        ? 'border-cyan-500/60 bg-cyan-500/10 text-cyan-200'
                        : 'border-slate-800 bg-slate-950/60 text-slate-300 hover:bg-slate-800/60'
                    }`}
                  >
                    <input
                      type="checkbox"
                      checked={selectedBulkIds.includes(st.id)}
                      onChange={() => toggleBulkSelect(st.id)}
                      onClick={(e) => e.stopPropagation()}
                      className="mt-1 rounded border-slate-700"
                      aria-label={`Select ${st.name}`}
                    />
                    <button
                      type="button"
                      onClick={() => void handleSelectStack(st.id)}
                      className="min-w-0 flex-1 text-left focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-cyan-400/60"
                    >
                      <div className="flex items-center justify-between gap-1 font-semibold">
                        <span className="truncate">{st.name}</span>
                        <span className={`shrink-0 rounded px-1.5 py-0.5 text-[10px] ${statusBadgeCls}`}>{st.status}</span>
                      </div>
                      <div className="mt-1 truncate font-mono text-[10px] text-slate-400">{st.disk_path}</div>
                    </button>
                  </div>
                );
              })}
              {filteredStacks.length === 0 && (
                <div className="p-2 text-xs text-slate-400">
                  {stacks.length === 0 ? 'No managed stacks yet — adopt from below or create one.' : 'No stacks match current filter.'}
                </div>
              )}
            </div>
          </div>

          <div className="border-t border-slate-800 pt-3">
            <div className="mb-2 flex items-center justify-between text-xs">
              <span className="font-semibold uppercase text-amber-300">External / Running ({externalStacks.length})</span>
              <div className="flex items-center gap-1.5">
                {externalStacks.length > 0 && (
                  <button type="button" onClick={handleAdoptAll} className="rounded bg-cyan-500 px-2 py-0.5 text-[10px] font-semibold text-slate-950 hover:bg-cyan-400">
                    Adopt All
                  </button>
                )}
                <button type="button" onClick={() => void discoverQ.refetch()} className="text-slate-400 hover:text-slate-200" title="Refresh discovery">
                  <RefreshCw className={`h-3 w-3 ${discoverQ.isFetching ? 'animate-spin' : ''}`} />
                </button>
              </div>
            </div>
            <div className="max-h-72 space-y-1.5 overflow-y-auto">
              {externalStacks.map((ds) => (
                <div key={ds.name} className="flex items-center justify-between gap-2 rounded-lg border border-slate-800/80 bg-slate-950/70 px-2.5 py-2 text-xs">
                  <div className="min-w-0">
                    <div className="truncate font-medium text-slate-200">{ds.name}</div>
                    <div className="text-[10px] text-slate-500">{ds.running_count}/{ds.container_count} • {ds.source}</div>
                  </div>
                  <button
                    type="button"
                    onClick={() => handleAdoptOne(ds)}
                    className="seaport-btn-secondary shrink-0 px-2 py-1 text-[11px] text-cyan-300"
                  >
                    Adopt
                  </button>
                </div>
              ))}
              {externalStacks.length === 0 && <div className="p-1 text-[11px] text-slate-500">All detected stacks are managed.</div>}
            </div>
          </div>
        </div>

        <div className="seaport-card p-4 lg:col-span-9">
          {!activeStack ? (
            <div className="py-12 text-center text-sm text-slate-500">Select or create a stack to open the Web IDE.</div>
          ) : (
            <div className="space-y-4">
              <div className="flex flex-wrap items-center justify-between gap-3 border-b border-slate-800 pb-3">
                <div>
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="text-lg font-bold">{activeStack.project_slug}/{activeStack.name}</span>
                    {buildConfig?.build_method === 'git_repository' && buildConfig.repo_url && (
                      <span
                        title={`${buildConfig.repo_url} (${buildConfig.reference || 'default'}) — ${buildConfig.compose_path || ''}`}
                        className="inline-flex max-w-xs items-center gap-1 truncate rounded-full border border-orange-500/40 bg-orange-500/10 px-2 py-0.5 font-mono text-[10px] text-orange-200"
                      >
                        Git: {buildConfig.repo_url.replace(/^https?:\/\//, '').replace(/\.git$/, '')}
                        {buildConfig.last_commit_sha ? `@${buildConfig.last_commit_sha.slice(0, 7)}` : ''}
                        {buildConfig.gitops_updates ? ' · GitOps' : ''}
                      </span>
                    )}
                    {activeStack.preview_pr ? (
                      <span
                        title={isTH ? 'Stack ชั่วคราวของ Pull Request: ไม่ได้รับ Vault secrets และจะถูกลบเมื่อปิด Pull Request' : 'Temporary stack of a pull request: it gets no Vault secrets and is removed when the pull request closes'}
                        className="rounded-full border border-amber-500/40 bg-amber-500/15 px-2 py-0.5 text-[10px] font-semibold text-amber-300"
                      >
                        PR #{activeStack.preview_pr} preview
                      </span>
                    ) : null}
                    {buildConfig && buildConfig.build_method !== 'git_repository' && buildConfig.build_method !== 'pr_preview' && (
                      <span className="rounded-full border border-slate-700 bg-slate-800/60 px-2 py-0.5 text-[10px] text-slate-300">
                        {buildConfig.build_method.replace('_', ' ')}
                      </span>
                    )}
                    {isDirty && (
                      <span className="rounded-full border border-amber-500/40 bg-amber-500/15 px-2 py-0.5 text-[10px] font-semibold text-amber-300">
                        {isTH ? 'ยังไม่บันทึก' : 'Unsaved'}
                      </span>
                    )}
                  </div>
                  <div className="font-mono text-xs text-slate-400">{activeStack.disk_path}</div>
                </div>
                <div className="flex flex-wrap items-center gap-2">
                  {/* Cluster 1: Authoring */}
                  <div className="flex flex-wrap items-center gap-1.5 rounded-xl border border-slate-800 bg-slate-950/60 p-1">
                    <button
                      type="button"
                      onClick={() => void handleSave()}
                      disabled={!!readError || loadingFiles}
                      className={`seaport-btn-secondary py-1.5 text-xs disabled:cursor-not-allowed disabled:opacity-50 ${
                        isDirty ? 'border-amber-500/50 text-amber-200' : ''
                      }`}
                    >
                      <Save className="h-3.5 w-3.5" /> {t.stacks.save}
                      <kbd className="seaport-kbd hidden text-[9px] sm:inline">Ctrl+S</kbd>
                    </button>
                    <button
                      type="button"
                      onClick={() => void handleResolve()}
                      disabled={!!readError || loadingFiles}
                      className="seaport-btn-secondary py-1.5 text-xs disabled:cursor-not-allowed disabled:opacity-50"
                    >
                      {t.stacks.resolved}
                    </button>
                    <div ref={toolsRef} className="relative">
                      <button
                        type="button"
                        onClick={() => setToolsOpen((v) => !v)}
                        aria-expanded={toolsOpen}
                        className="seaport-btn-secondary py-1.5 text-xs"
                      >
                        <Sparkles className="h-3.5 w-3.5 text-cyan-400" /> Tools <ChevronDown className="h-3 w-3" />
                      </button>
                      {toolsOpen && (
                        <div className="absolute right-0 z-30 mt-1.5 w-52 rounded-xl border border-slate-700 bg-slate-900 p-1.5 text-xs shadow-2xl">
                          <button
                            type="button"
                            onClick={() => {
                              setToolsOpen(false);
                              void handleLint();
                            }}
                            className="flex w-full items-center gap-2 rounded-lg px-2.5 py-2 text-left text-slate-200 hover:bg-slate-800"
                          >
                            <Shield className="h-3.5 w-3.5 text-emerald-400" /> Security Lint
                          </button>
                          <button
                            type="button"
                            disabled={diagLoading}
                            onClick={() => {
                              setToolsOpen(false);
                              void handleSmartDiagnose();
                            }}
                            className="flex w-full items-center gap-2 rounded-lg px-2.5 py-2 text-left text-cyan-300 hover:bg-slate-800 disabled:opacity-50"
                          >
                            <Sparkles className="h-3.5 w-3.5" /> {diagLoading ? 'Analyzing...' : 'Smart Diagnose'}
                          </button>
                          <button
                            type="button"
                            onClick={() => {
                              setToolsOpen(false);
                              openClonePanel();
                            }}
                            className="flex w-full items-center gap-2 rounded-lg px-2.5 py-2 text-left text-slate-200 hover:bg-slate-800"
                          >
                            <Copy className="h-3.5 w-3.5 text-sky-400" /> Promote / Clone
                          </button>
                          <button
                            type="button"
                            onClick={() => {
                              setToolsOpen(false);
                              void handleExportBundle(false);
                            }}
                            className="flex w-full items-center gap-2 rounded-lg px-2.5 py-2 text-left text-slate-200 hover:bg-slate-800"
                          >
                            <FileDown className="h-3.5 w-3.5 text-indigo-400" /> Export Portable Bundle
                          </button>
                          <button
                            type="button"
                            disabled={driftLoading}
                            onClick={() => {
                              setToolsOpen(false);
                              void handleCheckDrift();
                            }}
                            className="flex w-full items-center gap-2 rounded-lg px-2.5 py-2 text-left text-slate-200 hover:bg-slate-800 disabled:opacity-50"
                          >
                            <GitCompareArrows className="h-3.5 w-3.5 text-amber-400" /> {driftLoading ? 'Checking Drift...' : 'Check Disk Drift'}
                          </button>
                        </div>
                      )}
                    </div>
                  </div>

                  {/* Cluster 2: Lifecycle */}
                  <div className="flex flex-wrap items-center gap-1.5 rounded-xl border border-slate-800 bg-slate-950/60 p-1">
                    <button type="button" onClick={() => void handleAction('pull')} className="seaport-btn-secondary py-1.5 text-xs"><Download className="h-3.5 w-3.5" /> {t.stacks.pull}</button>
                    <button type="button" onClick={() => void handleAction('restart')} className="seaport-btn-secondary py-1.5 text-xs"><RotateCw className="h-3.5 w-3.5" /> Restart</button>
                    <button
                      type="button"
                      onClick={() => void handleAction('rollout')}
                      className="seaport-btn-secondary py-1.5 text-xs"
                      title={isTH
                        ? 'เปลี่ยน container ที่อยู่หลัง Proxy Route ของ Stack นี้โดยไม่ตัดทราฟฟิก ต้องมี Proxy Route ก่อน หากไม่มีให้ใช้ Pull แล้ว Up'
                        : "Replaces the container behind this stack's proxy route without interrupting traffic. Needs a proxy route; without one use Pull and Up."}
                    >
                      <Rocket className="h-3.5 w-3.5" /> Rollout
                    </button>
                    <button type="button" onClick={() => void handleAction('up')} className="seaport-btn-primary py-1.5 text-xs"><Play className="h-3.5 w-3.5" /> {t.stacks.up}</button>
                    <button type="button" onClick={() => void handleAction('down')} className="seaport-btn-danger py-1.5 text-xs"><Square className="h-3.5 w-3.5" /> {t.stacks.down}</button>
                  </div>

                  {/* Cluster 3: Destructive */}
                  <button
                    type="button"
                    onClick={() => void handleDelete()}
                    title={t.stacks.delete}
                    aria-label={t.stacks.delete}
                    className="seaport-btn-danger py-2"
                  >
                    <Trash2 className="h-3.5 w-3.5" />
                  </button>
                </div>
              </div>

              {showClone && (
                <form onSubmit={handleCloneStack} className="grid grid-cols-1 gap-3 rounded-lg border border-cyan-500/30 bg-slate-900/90 p-3 text-xs md:grid-cols-4">
                  <div className="md:col-span-4 flex items-center justify-between">
                    <span className="font-semibold text-cyan-200">Promote / Clone "{activeStack.name}" (File-First + Vault Safety)</span>
                    <button type="button" onClick={() => setShowClone(false)} className="text-slate-400 hover:text-slate-200">Close</button>
                  </div>
                  <div>
                    <label className="mb-1 block text-[11px] text-slate-400">New Stack Name</label>
                    <input value={cloneName} onChange={(e) => setCloneName(e.target.value)} required className="seaport-input w-full" placeholder="e.g. api-prod" />
                  </div>
                  <div>
                    <label className="mb-1 block text-[11px] text-slate-400">Target Environment</label>
                    <select value={cloneEnvId} onChange={(e) => setCloneEnvId(e.target.value)} className="seaport-input w-full">
                      {(allEnvsQ.data || []).map((en) => (
                        <option key={en.id} value={en.id}>{en.name} ({en.slug})</option>
                      ))}
                    </select>
                  </div>
                  <div>
                    <label className="mb-1 block text-[11px] text-slate-400">Target Node</label>
                    <select value={cloneNodeId} onChange={(e) => setCloneNodeId(e.target.value)} className="seaport-input w-full">
                      {(nodesQ.data || []).map((n) => (
                        <option key={n.id} value={n.id} disabled={n.status === 'maintenance'}>
                          {n.name} ({n.status})
                        </option>
                      ))}
                    </select>
                  </div>
                  <div className="flex flex-col justify-between gap-2">
                    <label className="flex items-center gap-2 pt-4 text-[11px] text-slate-300">
                      <input type="checkbox" checked={cloneIncludeEnv} onChange={(e) => setCloneIncludeEnv(e.target.checked)} className="rounded border-slate-700" />
                      <span>Copy `.env` secrets</span>
                    </label>
                    <div className="flex gap-2">
                      <button type="submit" disabled={cloning} className="seaport-btn-primary flex-1 justify-center">
                        {cloning ? 'Cloning...' : 'Confirm Clone'}
                      </button>
                      <button type="button" onClick={() => handleExportBundle(true)} className="seaport-btn-secondary" title="Export bundle including .env">
                        Export +.env
                      </button>
                    </div>
                  </div>
                </form>
              )}

              {readError && (
                <div className="flex items-center gap-2 rounded-lg border border-amber-500/40 bg-amber-500/10 px-3 py-2 text-xs text-amber-200">
                  <AlertTriangle className="h-4 w-4 shrink-0" />
                  <span>Failed to read stack files on disk ({readError}). Save is disabled to prevent overwriting existing files.</span>
                </div>
              )}

              {driftReport && (
                <div className={`space-y-2 rounded-lg border p-3 text-xs ${
                  !driftReport.reachable || driftReport.drifted
                    ? 'border-amber-500/40 bg-amber-500/10 text-amber-200'
                    : 'border-emerald-500/30 bg-emerald-500/10 text-emerald-200'
                }`}>
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="font-semibold">
                      {!driftReport.reachable
                        ? `Host file check unreachable: ${driftReport.error || 'agent offline'}`
                        : driftReport.drifted
                          ? `File-First Disk Drift Detected (${driftReport.compose_drifted ? 'compose modified on host' : ''}${driftReport.compose_drifted && driftReport.env_drifted ? ' + ' : ''}${driftReport.env_drifted ? '.env modified on host' : ''})`
                          : `In sync with revision #${driftReport.latest_revision_num || 1}`}
                    </div>
                    <div className="flex items-center gap-2">
                      {driftReport.reachable && driftReport.drifted && (
                        <button type="button" onClick={handleSyncDisk} disabled={syncingDisk} className="seaport-btn-primary py-1 text-[11px]">
                          {syncingDisk ? 'Syncing...' : 'Sync Disk -> Revision'}
                        </button>
                      )}
                      <button type="button" onClick={() => setDriftReport(null)} className="text-slate-400 hover:text-slate-200">Dismiss</button>
                    </div>
                  </div>
                  {driftReport.reachable && driftReport.drifted && driftReport.disk_compose_yaml !== undefined && (() => {
                    const d = computeRevisionDiff(driftReport.revision_compose_yaml || '', driftReport.disk_compose_yaml || '');
                    return (
                      <details className="rounded border border-slate-800/80 bg-slate-950/70 p-2 text-slate-200">
                        <summary className="cursor-pointer font-mono text-[11px] text-cyan-300">
                          View Disk vs Revision Diff (+{d.added} / -{d.removed} lines)
                        </summary>
                        <pre className="mt-2 max-h-52 overflow-auto font-mono text-[11px]">
                          {d.lines.map((ln, idx) => (
                            <div
                              key={idx}
                              className={
                                ln.kind === 'add'
                                  ? 'bg-emerald-500/15 text-emerald-300'
                                  : ln.kind === 'del'
                                    ? 'bg-rose-500/15 text-rose-300'
                                    : 'text-slate-400'
                              }
                            >
                              {ln.kind === 'add' ? '+ ' : ln.kind === 'del' ? '- ' : '  '}
                              {ln.text}
                            </div>
                          ))}
                        </pre>
                      </details>
                    );
                  })()}
                </div>
              )}

              {lintFindings.length > 0 && (
                <div className="space-y-1.5 rounded-lg border border-amber-500/30 bg-amber-500/10 p-3 text-xs">
                  {lintFindings.map((f, idx) => (
                    <div key={idx} className="flex items-center gap-2 text-amber-200">
                      <AlertTriangle className="h-3.5 w-3.5 shrink-0" />
                      <span className="font-semibold uppercase">[{f.severity}]</span>
                      <span>{f.service}: {f.message}</span>
                    </div>
                  ))}
                </div>
              )}

              {diagReport && (
                <div className="space-y-2 rounded-lg border border-cyan-500/30 bg-slate-950/90 p-3 text-xs">
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <span className="font-semibold text-cyan-300">{diagReport.summary}</span>
                    <div className="flex items-center gap-2">
                      <span className="rounded bg-slate-800 px-2 py-0.5 font-mono text-[10px] text-slate-300">engine: {diagReport.engine}</span>
                      <button type="button" onClick={() => setDiagReport(null)} className="text-slate-400 hover:text-slate-200">Dismiss</button>
                    </div>
                  </div>
                  {(diagReport.findings || []).length > 0 && (
                    <div className="space-y-1.5">
                      {diagReport.findings.map((f, idx) => (
                        <div key={idx} className="rounded border border-slate-800 bg-slate-900/70 p-2">
                          <div className="flex items-center gap-2 font-semibold">
                            <span className={`uppercase ${f.severity === 'critical' ? 'text-rose-400' : f.severity === 'warning' ? 'text-amber-300' : 'text-cyan-300'}`}>
                              [{f.severity}]
                            </span>
                            <span className="text-slate-100">{f.title}</span>
                            {f.code && <span className="font-mono text-[10px] text-slate-500">({f.code})</span>}
                          </div>
                          <div className="mt-0.5 text-slate-300">{f.detail}</div>
                          <div className="mt-1 font-mono text-[11px] text-emerald-300">Fix: {f.recommendation}</div>
                        </div>
                      ))}
                    </div>
                  )}
                  {diagReport.llm_analysis && (
                    <pre className="max-h-48 overflow-auto whitespace-pre-wrap rounded border border-indigo-500/30 bg-slate-900 p-2.5 font-sans text-xs text-slate-200">
                      {diagReport.llm_analysis}
                    </pre>
                  )}
                  {diagReport.llm_error && (
                    <div className="text-[11px] text-amber-300">LLM fallback note: {diagReport.llm_error}</div>
                  )}
                </div>
              )}

              <div className="flex flex-wrap gap-2 border-b border-slate-800 pb-2 text-xs">
                {(['editor', 'resolved', 'topology', 'logs', 'deployments', 'revisions'] as const).map((tb) => (
                  <button
                    key={tb}
                    type="button"
                    onClick={() => setTab(tb)}
                    className={`rounded-lg px-3 py-1.5 font-medium ${tab === tb ? 'bg-cyan-500 text-slate-950' : 'bg-slate-800 text-slate-300'}`}
                  >
                    {tb === 'editor'
                      ? 'IDE (.yaml + .env)'
                      : tb === 'resolved'
                      ? t.stacks.resolved
                      : tb === 'topology'
                      ? t.stacks.topology
                      : tb === 'logs'
                      ? t.stacks.logs
                      : tb === 'revisions'
                      ? 'Revisions'
                      : 'Deployments & Builds'}
                  </button>
                ))}
              </div>

              {tab === 'editor' && (
                <div className="space-y-3">
                  <div className="flex items-center justify-between gap-2 text-xs">
                    <span className="text-slate-400">
                      {isTH ? 'โหมดจัดวางตัวแก้ไขโค้ด' : 'Editor Layout'}
                    </span>
                    <div className="flex rounded-lg border border-slate-800 bg-slate-950/70 p-0.5 text-[11px]">
                      {([
                        { id: 'split', label: 'Split (.yaml + .env)' },
                        { id: 'yaml', label: composeFilename },
                        { id: 'env', label: '.env' },
                      ] as const).map((m) => (
                        <button
                          key={m.id}
                          type="button"
                          onClick={() => setEditorLayout(m.id)}
                          className={`rounded-md px-2.5 py-1 font-medium transition ${
                            editorLayout === m.id ? 'bg-cyan-500/20 text-cyan-200' : 'text-slate-400 hover:text-slate-200'
                          }`}
                        >
                          {m.label}
                        </button>
                      ))}
                    </div>
                  </div>
                  <Suspense fallback={<EditorSkeleton />}>
                    <div className={editorLayout === 'split' ? 'grid grid-cols-1 gap-4 xl:grid-cols-3' : 'grid grid-cols-1 gap-4'}>
                      {editorLayout !== 'env' && (
                        <div className={editorLayout === 'split' ? 'xl:col-span-2' : ''}>
                          <div className="mb-1.5 text-xs font-medium text-slate-400">{composeFilename} (monaco-yaml)</div>
                          <MonacoComposeIDE
                            stackId={activeStack.id}
                            filename={composeFilename}
                            language="yaml"
                            value={composeYAML}
                            readOnly={!!readError || loadingFiles}
                            onChange={setComposeYAML}
                            onSave={() => void handleSave()}
                          />
                        </div>
                      )}
                      {editorLayout !== 'yaml' && (
                        <div>
                          <div className="mb-1.5 text-xs font-medium text-slate-400">{t.stacks.dotEnvFile}</div>
                          <MonacoComposeIDE
                            stackId={activeStack.id}
                            filename=".env"
                            language="ini"
                            value={dotEnv}
                            readOnly={!!readError || loadingFiles}
                            onChange={setDotEnv}
                            onSave={() => void handleSave()}
                          />
                        </div>
                      )}
                    </div>
                  </Suspense>
                </div>
              )}

              {tab === 'resolved' && (
                <div className="space-y-4">
                  {!resolved ? (
                    <div className="text-xs text-slate-400">Click "{t.stacks.resolved}" above to inspect interpolated compose YAML, env precedence, and pre-flight warnings.</div>
                  ) : (
                    <>
                      {resolved.pre_flight_issues && resolved.pre_flight_issues.length > 0 && (
                        <div className="rounded-lg border border-amber-500/40 bg-amber-500/10 p-3 text-xs text-amber-200">
                          <div className="mb-1 font-semibold">{t.stacks.preflightWarnings}</div>
                          {resolved.pre_flight_issues.map((i, k) => (
                            <div key={k}>• [{i.severity}] {i.service}.{i.field}: {i.message}</div>
                          ))}
                        </div>
                      )}
                      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
                        <div>
                          <div className="mb-1 text-xs font-semibold text-slate-300">Resolved YAML</div>
                          <pre className="max-h-96 overflow-auto rounded-lg border border-slate-800 bg-slate-950 p-3 font-mono text-xs text-emerald-300">
                            {resolved.resolved_yaml}
                          </pre>
                        </div>
                        <div>
                          <div className="mb-1 text-xs font-semibold text-slate-300">{t.stacks.envPrecedence}</div>
                          <div className="max-h-96 overflow-auto rounded-lg border border-slate-800 bg-slate-950 p-2 text-xs">
                            {(resolved.env_precedence || []).map((ep, idx) => (
                              <div key={idx} className="flex items-center justify-between border-b border-slate-900 py-1.5 font-mono">
                                <span className="text-cyan-300">{ep.service}.{ep.key}</span>
                                <span className="text-slate-300">{ep.value}</span>
                                <span className="rounded bg-slate-800 px-1.5 py-0.5 text-[10px] text-slate-400">
                                  {ep.source}{ep.overridden ? ' (overrides .env)' : ''}
                                </span>
                              </div>
                            ))}
                          </div>
                        </div>
                      </div>
                    </>
                  )}
                </div>
              )}

              {tab === 'topology' && (
                <Suspense fallback={<EditorSkeleton />}>
                  <div>
                    <TopologyGraph graph={resolved?.topology || EMPTY_TOPOLOGY} />
                    {!resolved && (
                      <div className="mt-3 flex flex-wrap items-center justify-between gap-2 rounded-lg border border-slate-800 bg-slate-950/70 px-3 py-2 text-xs text-slate-300">
                        <span>{isTH ? 'ยังไม่ได้จำลองกราฟ Topology จาก Compose ปัจจุบัน' : `Run "${t.stacks.resolved}" to populate the live ELK topology layout.`}</span>
                        <button
                          type="button"
                          onClick={() => void handleResolve()}
                          disabled={!!readError || loadingFiles}
                          className="seaport-btn-primary py-1 text-xs disabled:opacity-50"
                        >
                          Resolve &amp; Render Topology
                        </button>
                      </div>
                    )}
                  </div>
                </Suspense>
              )}

              {tab === 'logs' && <VirtualizedLogViewer ssePath={`/api/v1/stacks/${activeStack.id}/logs`} />}

              {tab === 'deployments' && (
                <div className="space-y-4 text-xs">
                  <form onSubmit={handleBuildSubmit} className="space-y-3 rounded-lg border border-slate-800 bg-slate-950/70 p-4">
                    <div className="flex items-center gap-2 font-semibold text-slate-100">
                      <Hammer className="h-4 w-4 text-cyan-400" /> Trigger Image Build (Zone 3 Build Agent / BuildKit)
                    </div>
                    <div className="grid grid-cols-1 gap-2 sm:grid-cols-3">
                      <select className="seaport-input" value={buildTool} onChange={(e) => setBuildTool(e.target.value as 'dockerfile' | 'railpack' | 'compose')}>
                        <option value="dockerfile">Dockerfile (buildx)</option>
                        <option value="railpack">Railpack</option>
                        <option value="compose">Compose Build</option>
                      </select>
                      <input
                        className="seaport-input font-mono"
                        placeholder={`seaport/${activeStack.name}:latest`}
                        value={buildTag}
                        onChange={(e) => setBuildTag(e.target.value)}
                      />
                      <select className="seaport-input" value={buildNodeId} onChange={(e) => setBuildNodeId(e.target.value)}>
                        <option value="">Auto-select Zone 3 Build / Stack Node</option>
                        {(nodesQ.data || []).map((n) => (
                          <option key={n.id} value={n.id}>{n.name} [{n.role}] ({n.status})</option>
                        ))}
                      </select>
                    </div>
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex items-center gap-4 text-slate-300">
                        <label className="flex items-center gap-1.5">
                          <input type="checkbox" checked={buildPush} onChange={(e) => setBuildPush(e.target.checked)} />
                          Push to registry
                        </label>
                        <label className="flex items-center gap-1.5">
                          <input type="checkbox" checked={buildScan} onChange={(e) => setBuildScan(e.target.checked)} />
                          Trivy / Grype CVE Scan after build
                        </label>
                      </div>
                      <button type="submit" className="seaport-btn-primary">
                        <Hammer className="h-3.5 w-3.5" /> Start Build
                      </button>
                    </div>
                  </form>

                  <div className="space-y-2">
                    <div className="flex items-center justify-between">
                      <span className="font-semibold uppercase text-slate-400">Deployment & Build History</span>
                      <button type="button" onClick={() => void deploymentsQ.refetch()} className="seaport-btn-secondary py-1 text-[11px]">
                        <RefreshCw className={`h-3 w-3 ${deploymentsQ.isFetching ? 'animate-spin' : ''}`} /> Refresh
                      </button>
                    </div>
                    {(deploymentsQ.data || []).map((dep) => (
                      <div key={dep.id} className="space-y-2 rounded-lg border border-slate-800 bg-slate-950/70 p-3">
                        <div className="flex flex-wrap items-center justify-between gap-2">
                          <div className="flex items-center gap-2 font-mono">
                            <span className={`rounded px-1.5 py-0.5 text-[10px] font-semibold ${
                              dep.status === 'completed'
                                ? 'bg-emerald-500/15 text-emerald-300'
                                : dep.status === 'failed'
                                ? 'bg-rose-500/15 text-rose-300'
                                : 'bg-cyan-500/15 text-cyan-300'
                            }`}>{dep.status}</span>
                            <span className="font-semibold text-slate-200">{dep.trigger_type}</span>
                            {dep.commit_sha && <span className="text-slate-400">@{dep.commit_sha.slice(0, 7)}</span>}
                          </div>
                          <span className="text-slate-500">{dep.created_at ? new Date(dep.created_at).toLocaleString() : '-'}</span>
                        </div>
                        {dep.logs_text && (
                          <pre className="max-h-40 overflow-auto rounded border border-slate-800 bg-slate-950 p-2 font-mono text-[11px] text-slate-300">
                            {dep.logs_text}
                          </pre>
                        )}
                      </div>
                    ))}
                    {(deploymentsQ.data || []).length === 0 && (
                      <div className="text-slate-500">No deployments or builds recorded for this stack yet.</div>
                    )}
                  </div>
                </div>
              )}

              {tab === 'revisions' && (
                <div className="space-y-3 text-xs">
                  <div className="flex items-center justify-between">
                    <span className="flex items-center gap-1.5 font-semibold uppercase text-slate-400">
                      <History className="h-3.5 w-3.5 text-cyan-400" /> Stack Compose Revision History (.env encrypted in Vault)
                    </span>
                    <button type="button" onClick={() => void revisionsQ.refetch()} className="seaport-btn-secondary py-1 text-[11px]">
                      <RefreshCw className={`h-3 w-3 ${revisionsQ.isFetching ? 'animate-spin' : ''}`} /> Refresh
                    </button>
                  </div>
                  {(revisionsQ.data || []).map((rev) => (
                    <div key={rev.id} className="space-y-2 rounded-lg border border-slate-800 bg-slate-950/70 p-3">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <div className="flex flex-wrap items-center gap-2">
                          <span className="rounded bg-cyan-500/20 px-2 py-0.5 font-mono font-bold text-cyan-300">#{rev.revision_num}</span>
                          <span className="font-semibold text-slate-200">{rev.message || 'Saved revision'}</span>
                          <span className="text-slate-400">by {rev.actor_email || 'system'}</span>
                          {rev.has_dot_env && (
                            <span className="rounded bg-emerald-500/15 px-1.5 py-0.5 text-[10px] text-emerald-300">Encrypted .env</span>
                          )}
                        </div>
                        <div className="flex items-center gap-2">
                          <span className="text-slate-500">{rev.created_at ? new Date(rev.created_at).toLocaleString() : '-'}</span>
                          <button
                            type="button"
                            onClick={() => handleRestoreRevision(rev)}
                            className="seaport-btn-secondary py-1 text-[11px] text-amber-300"
                          >
                            Restore Revision
                          </button>
                        </div>
                      </div>
                      <details className="rounded border border-slate-800/80 bg-slate-900/60 p-2">
                        <summary className="cursor-pointer font-mono text-[11px] text-slate-400">Preview {rev.compose_filename}</summary>
                        <pre className="mt-2 max-h-48 overflow-auto font-mono text-[11px] text-emerald-300">{rev.compose_yaml}</pre>
                      </details>
                      {(() => {
                        const diff = computeRevisionDiff(rev.compose_yaml, composeYAML);
                        return (
                          <details className="rounded border border-slate-800/80 bg-slate-950/70 p-2">
                            <summary className="cursor-pointer font-mono text-[11px] text-cyan-300">
                              Diff vs Current Editor (+{diff.added} / -{diff.removed} lines)
                            </summary>
                            <pre className="mt-2 max-h-56 overflow-auto font-mono text-[11px] leading-relaxed">
                              {diff.lines.map((ln, idx) => (
                                <div
                                  key={idx}
                                  className={
                                    ln.kind === 'add'
                                      ? 'bg-emerald-500/15 text-emerald-300'
                                      : ln.kind === 'del'
                                        ? 'bg-rose-500/15 text-rose-300'
                                        : 'text-slate-400'
                                  }
                                >
                                  {ln.kind === 'add' ? '+ ' : ln.kind === 'del' ? '- ' : '  '}
                                  {ln.text}
                                </div>
                              ))}
                            </pre>
                          </details>
                        );
                      })()}
                    </div>
                  ))}
                  {(revisionsQ.data || []).length === 0 && (
                    <div className="text-slate-500">No revisions recorded yet — save the stack to create revision #1.</div>
                  )}
                </div>
              )}
            </div>
          )}
        </div>
      </div>
    </div>
  );
}
