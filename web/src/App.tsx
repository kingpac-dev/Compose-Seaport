import React, { Suspense, lazy, useEffect, useRef, useState } from 'react';
import { QueryClient, QueryClientProvider, useQuery } from '@tanstack/react-query';
import { Anchor, ArrowRightLeft, Box, ChevronRight, Cpu, FolderKanban, Globe, HelpCircle, KeyRound, LayoutDashboard, Layers, LogOut, Menu, RefreshCw, Rocket, Search, Server, Settings, X } from 'lucide-react';
import { apiFetch, type EndpointItem, type Environment, type Organization, type Project, type SetupStatus, type StackItem } from './api/client';
import { CommandPalette } from './components/CommandPalette';
import { ConfirmProvider } from './components/ConfirmDialog';
import { ShortcutHelpModal } from './components/ShortcutHelpModal';
import { BootSplash, PageSkeleton } from './components/Skeleton';
import { ToastProvider } from './components/ToastProvider';
import { I18nProvider, useI18n } from './i18n';

const loadArchitecturePage = () => import('./pages/ArchitecturePage');
const loadDashboardPage = () => import('./pages/DashboardPage');
const loadEndpointsPage = () => import('./pages/EndpointsPage');
const loadLoginPage = () => import('./pages/LoginPage');
const loadNodesPage = () => import('./pages/NodesPage');
const loadPortainerBridgePage = () => import('./pages/PortainerBridgePage');
const loadProjectsPage = () => import('./pages/ProjectsPage');
const loadRegistriesPage = () => import('./pages/RegistriesPage');
const loadResourcesPage = () => import('./pages/ResourcesPage');
const loadSettingsPage = () => import('./pages/SettingsPage');
const loadSetupWizardPage = () => import('./pages/SetupWizardPage');
const loadStacksPage = () => import('./pages/StacksPage');
const loadTemplatesPage = () => import('./pages/TemplatesPage');

const ArchitecturePage = lazy(() => loadArchitecturePage().then((m) => ({ default: m.ArchitecturePage })));
const DashboardPage = lazy(() => loadDashboardPage().then((m) => ({ default: m.DashboardPage })));
const EndpointsPage = lazy(() => loadEndpointsPage().then((m) => ({ default: m.EndpointsPage })));
const LoginPage = lazy(() => loadLoginPage().then((m) => ({ default: m.LoginPage })));
const NodesPage = lazy(() => loadNodesPage().then((m) => ({ default: m.NodesPage })));
const PortainerBridgePage = lazy(() => loadPortainerBridgePage().then((m) => ({ default: m.PortainerBridgePage })));
const ProjectsPage = lazy(() => loadProjectsPage().then((m) => ({ default: m.ProjectsPage })));
const RegistriesPage = lazy(() => loadRegistriesPage().then((m) => ({ default: m.RegistriesPage })));
const ResourcesPage = lazy(() => loadResourcesPage().then((m) => ({ default: m.ResourcesPage })));
const SettingsPage = lazy(() => loadSettingsPage().then((m) => ({ default: m.SettingsPage })));
const SetupWizardPage = lazy(() => loadSetupWizardPage().then((m) => ({ default: m.SetupWizardPage })));
const StacksPage = lazy(() => loadStacksPage().then((m) => ({ default: m.StacksPage })));
const TemplatesPage = lazy(() => loadTemplatesPage().then((m) => ({ default: m.TemplatesPage })));

const PAGE_LOADERS: Record<PageKey, () => Promise<unknown>> = {
  dashboard: loadDashboardPage,
  architecture: loadArchitecturePage,
  stacks: loadStacksPage,
  resources: loadResourcesPage,
  endpoints: loadEndpointsPage,
  templates: loadTemplatesPage,
  projects: loadProjectsPage,
  nodes: loadNodesPage,
  registries: loadRegistriesPage,
  portainer: loadPortainerBridgePage,
  settings: loadSettingsPage,
};

function prefetchPage(key: PageKey) {
  void PAGE_LOADERS[key]?.();
}

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 15_000,
      gcTime: 300_000,
      refetchOnWindowFocus: false,
      retry: (failureCount, err) => {
        const msg = String(err || '').toLowerCase();
        if (
          msg.includes('401') ||
          msg.includes('403') ||
          msg.includes('404') ||
          msg.includes('authentication') ||
          msg.includes('forbidden') ||
          msg.includes('superadmin')
        ) {
          return false;
        }
        return failureCount < 1;
      },
    },
  },
});

type PageKey = 'dashboard' | 'architecture' | 'stacks' | 'resources' | 'projects' | 'nodes' | 'endpoints' | 'registries' | 'portainer' | 'templates' | 'settings';

const PAGE_PATHS: Record<PageKey, string> = {
  dashboard: '/',
  architecture: '/architecture',
  stacks: '/stacks',
  resources: '/resources',
  projects: '/projects',
  endpoints: '/endpoints',
  registries: '/registries',
  nodes: '/nodes',
  portainer: '/portainer',
  templates: '/templates',
  settings: '/settings',
};

function pageFromLocation(): PageKey {
  const path = window.location.pathname.toLowerCase();
  const hash = window.location.hash.toLowerCase();
  const combined = path + ' ' + hash;
  for (const key of Object.keys(PAGE_PATHS) as PageKey[]) {
    if (key === 'dashboard') continue;
    if (combined.includes(`/${key}`)) {
      return key;
    }
  }
  return 'dashboard';
}

function resolveEffectivePublicURL(configured?: string): string {
  const origin = window.location.origin;
  if (!configured || configured.trim() === '') return origin;
  try {
    const u = new URL(configured);
    const cfgHost = u.hostname.toLowerCase();
    const curHost = window.location.hostname.toLowerCase();
    const cfgLocal = cfgHost === 'localhost' || cfgHost === '127.0.0.1';
    const curLocal = curHost === 'localhost' || curHost === '127.0.0.1';
    if (cfgLocal && !curLocal) {
      return origin;
    }
    return configured.replace(/\/+$/, '');
  } catch {
    return origin;
  }
}

class AppErrorBoundary extends React.Component<{ children: React.ReactNode }, { hasError: boolean; message: string }> {
  constructor(props: { children: React.ReactNode }) {
    super(props);
    this.state = { hasError: false, message: '' };
  }
  static getDerivedStateFromError(error: Error) {
    return { hasError: true, message: error?.message || 'Unexpected UI error' };
  }
  render() {
    if (this.state.hasError) {
      return (
        <div className="flex min-h-screen flex-col items-center justify-center bg-slate-950 p-6 text-center text-slate-100">
          <div className="seaport-card max-w-md space-y-4 p-6">
            <div className="text-base font-bold text-rose-300">Compose Seaport encountered a UI error</div>
            <div className="rounded border border-slate-800 bg-slate-950 p-3 font-mono text-xs text-slate-300">{this.state.message}</div>
            <button
              type="button"
              onClick={() => {
                this.setState({ hasError: false, message: '' });
                window.location.reload();
              }}
              className="seaport-btn-primary mx-auto text-xs"
            >
              <RefreshCw className="h-3.5 w-3.5" /> Reload Compose Seaport
            </button>
          </div>
        </div>
      );
    }
    return this.props.children;
  }
}

function Shell() {
  const { t, locale, setLocale } = useI18n();
  const [page, setPage] = useState<PageKey>(pageFromLocation);
  const [selectedStackId, setSelectedStackId] = useState<string>('');
  const [orgId, setOrgId] = useState('');
  const [projectId, setProjectId] = useState('');
  const [envId, setEnvId] = useState('');
  const [activeEndpointId, setActiveEndpointId] = useState('');
  const [cmdOpen, setCmdOpen] = useState(false);
  const [helpOpen, setHelpOpen] = useState(false);
  const [gChordActive, setGChordActive] = useState(false);
  const [mobileNavOpen, setMobileNavOpen] = useState(false);
  const gChordTimerRef = useRef<number | null>(null);

  useEffect(() => {
    const onPopState = () => setPage(pageFromLocation());
    window.addEventListener('popstate', onPopState);
    return () => window.removeEventListener('popstate', onPopState);
  }, []);

  useEffect(() => {
    const CHORD_MAP: Record<string, PageKey> = {
      d: 'dashboard',
      a: 'architecture',
      s: 'stacks',
      r: 'resources',
      e: 'endpoints',
      p: 'projects',
      n: 'nodes',
      g: 'registries',
      b: 'portainer',
      t: 'templates',
      ',': 'settings',
    };

    const isEditableTarget = (target: EventTarget | null) => {
      if (!(target instanceof HTMLElement)) return false;
      const tag = target.tagName;
      if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT' || target.isContentEditable) {
        return true;
      }
      return Boolean(target.closest('.monaco-editor, .xterm'));
    };

    const clearChord = () => {
      if (gChordTimerRef.current) {
        window.clearTimeout(gChordTimerRef.current);
        gChordTimerRef.current = null;
      }
      setGChordActive(false);
    };

    const onKeyDown = (e: KeyboardEvent) => {
      if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault();
        clearChord();
        setHelpOpen(false);
        setCmdOpen((prev) => !prev);
        return;
      }
      if (e.key === 'Escape') {
        clearChord();
        setCmdOpen(false);
        setHelpOpen(false);
        setMobileNavOpen(false);
        return;
      }
      if (e.ctrlKey || e.metaKey || e.altKey || isEditableTarget(e.target)) {
        return;
      }

      if (gChordActive) {
        const dest = CHORD_MAP[e.key.toLowerCase()];
        clearChord();
        if (dest) {
          e.preventDefault();
          navigateTo(dest);
        }
        return;
      }

      if (e.key === '?') {
        e.preventDefault();
        setCmdOpen(false);
        setHelpOpen((prev) => !prev);
      } else if (e.key === '/') {
        const searchEl = document.querySelector<HTMLInputElement>('[data-seaport-search]');
        if (searchEl) {
          e.preventDefault();
          searchEl.focus();
          searchEl.select();
        }
      } else if (e.key.toLowerCase() === 'g') {
        e.preventDefault();
        setGChordActive(true);
        if (gChordTimerRef.current) window.clearTimeout(gChordTimerRef.current);
        gChordTimerRef.current = window.setTimeout(() => {
          setGChordActive(false);
          gChordTimerRef.current = null;
        }, 1000);
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [gChordActive]);

  useEffect(() => {
    const label = t.nav[page] || page;
    document.title = `${label} — Compose Seaport`;
  }, [page, t.nav]);

  const setupQ = useQuery({ queryKey: ['setup_status'], queryFn: () => apiFetch<SetupStatus>('/api/v1/setup/status') });
  const meQ = useQuery({
    queryKey: ['me'],
    queryFn: () => apiFetch<{ sub: string; email: string; name: string; sa?: boolean }>('/api/v1/auth/me'),
    enabled: setupQ.data?.initialized === true,
    retry: false,
  });

  const orgsQ = useQuery({
    queryKey: ['orgs'],
    queryFn: () => apiFetch<Organization[]>('/api/v1/orgs'),
    enabled: !!meQ.data,
  });
  const projsQ = useQuery({
    queryKey: ['projects', orgId],
    queryFn: () => apiFetch<Project[]>(`/api/v1/projects?org_id=${orgId}`),
    enabled: !!orgId,
  });
  const envsQ = useQuery({
    queryKey: ['envs', projectId],
    queryFn: () => apiFetch<Environment[]>(`/api/v1/environments?project_id=${projectId}`),
    enabled: !!projectId,
  });
  const endpointsQ = useQuery({
    queryKey: ['endpoints_sidebar', orgId],
    queryFn: () => apiFetch<EndpointItem[]>(`/api/v1/endpoints?org_id=${orgId}`),
    enabled: !!orgId,
  });
  const paletteStacksQ = useQuery({
    queryKey: ['stacks_palette', orgId],
    queryFn: () => apiFetch<StackItem[]>(`/api/v1/stacks?org_id=${encodeURIComponent(orgId)}`),
    enabled: !!orgId && cmdOpen,
  });

  useEffect(() => {
    const orgs = orgsQ.data;
    if (!orgs || orgs.length === 0) return;
    if (!orgId || !orgs.some((o) => o.id === orgId)) {
      setOrgId(orgs[0].id);
    }
  }, [orgsQ.data, orgId]);

  useEffect(() => {
    const projs = projsQ.data;
    if (!projs) return;
    if (projs.length === 0) {
      if (projectId) setProjectId('');
      return;
    }
    if (!projectId || !projs.some((p) => p.id === projectId)) {
      setProjectId(projs[0].id);
    }
  }, [projsQ.data, projectId]);

  useEffect(() => {
    const envs = envsQ.data;
    if (!envs) return;
    if (envs.length === 0) {
      if (envId) setEnvId('');
      return;
    }
    if (!envId || !envs.some((e) => e.id === envId)) {
      setEnvId(envs[0].id);
    }
  }, [envsQ.data, envId]);

  useEffect(() => {
    const eps = endpointsQ.data;
    if (!eps) return;
    if (eps.length === 0) {
      if (activeEndpointId) setActiveEndpointId('');
      return;
    }
    if (!activeEndpointId || !eps.some((e) => e.id === activeEndpointId)) {
      setActiveEndpointId(eps[0].id);
    }
  }, [endpointsQ.data, activeEndpointId]);

  function navigateTo(nextPage: PageKey) {
    setPage(nextPage);
    setMobileNavOpen(false);
    const targetPath = PAGE_PATHS[nextPage] || '/';
    if (window.location.pathname !== targetPath) {
      window.history.pushState(null, '', targetPath);
    }
  }

  if (setupQ.isLoading) {
    return <BootSplash label={locale === 'th' ? 'กำลังเชื่อมต่อ Control Plane...' : 'Connecting to Compose Seaport Control Plane...'} />;
  }

  if (setupQ.isError || !setupQ.data) {
    return (
      <div className="flex min-h-screen flex-col items-center justify-center gap-3 bg-slate-950 p-6 text-sm text-slate-300">
        <div className="text-rose-300">Unable to connect to Compose Seaport Control Plane.</div>
        <button type="button" onClick={() => void setupQ.refetch()} className="seaport-btn-primary text-xs">
          <RefreshCw className="h-3.5 w-3.5" /> Retry
        </button>
      </div>
    );
  }

  if (!setupQ.data.initialized) {
    return (
      <Suspense fallback={<BootSplash label="Loading Setup Wizard..." />}>
        <SetupWizardPage
          status={setupQ.data}
          onComplete={() => {
            void setupQ.refetch();
            void meQ.refetch();
          }}
        />
      </Suspense>
    );
  }

  if (meQ.isLoading) {
    return <BootSplash label={locale === 'th' ? 'กำลังตรวจสอบเซสชัน...' : 'Verifying session...'} />;
  }

  if (meQ.isError || !meQ.data) {
    return (
      <Suspense fallback={<BootSplash label="Loading Login..." />}>
        <LoginPage
          status={setupQ.data}
          onSuccess={() => {
            void meQ.refetch();
          }}
        />
      </Suspense>
    );
  }

  const activeProj = (projsQ.data || []).find((p) => p.id === projectId);
  const endpointsList = endpointsQ.data || [];
  const activeEndpoint = endpointsList.find((ep) => ep.id === activeEndpointId) || null;
  const effectivePublicURL = resolveEffectivePublicURL(setupQ.data.public_url);

  const navGroups: Array<{ label: string; items: Array<{ key: PageKey; label: string; icon: React.ReactNode }> }> = [
    {
      label: t.navGroups.overview,
      items: [
        { key: 'dashboard', label: t.nav.dashboard, icon: <LayoutDashboard className="h-4 w-4" /> },
        { key: 'architecture', label: t.nav.architecture, icon: <Cpu className="h-4 w-4" /> },
      ],
    },
    {
      label: t.navGroups.compute,
      items: [
        { key: 'stacks', label: t.nav.stacks, icon: <Layers className="h-4 w-4" /> },
        { key: 'resources', label: t.nav.resources, icon: <Box className="h-4 w-4" /> },
        { key: 'endpoints', label: t.nav.endpoints, icon: <Globe className="h-4 w-4" /> },
        { key: 'templates', label: t.nav.templates, icon: <Rocket className="h-4 w-4" /> },
      ],
    },
    {
      label: t.navGroups.delivery,
      items: [
        { key: 'projects', label: t.nav.projects, icon: <FolderKanban className="h-4 w-4" /> },
        { key: 'nodes', label: t.nav.nodes, icon: <Server className="h-4 w-4" /> },
        { key: 'registries', label: t.nav.registries, icon: <KeyRound className="h-4 w-4" /> },
        { key: 'portainer', label: t.nav.portainer, icon: <ArrowRightLeft className="h-4 w-4" /> },
      ],
    },
    {
      label: t.navGroups.governance,
      items: [{ key: 'settings', label: t.nav.settings, icon: <Settings className="h-4 w-4" /> }],
    },
  ];
  const navItems = navGroups.flatMap((g) => g.items);
  const userInitial = (meQ.data.email?.[0] || 'U').toUpperCase();

  async function logout() {
    try {
      await apiFetch('/api/v1/auth/logout', { method: 'POST' });
    } catch {
      // Clear client session even if server is temporarily unreachable
    } finally {
      localStorage.removeItem('seaport_token');
      queryClient.clear();
      window.location.reload();
    }
  }

  const sidebarContent = (
    <>
      <div className="mb-5 flex items-center justify-between px-1.5">
        <div className="flex items-center gap-2.5">
          <div className="flex h-9 w-9 items-center justify-center rounded-xl border border-cyan-500/30 bg-cyan-500/15 text-cyan-400 shadow-sm shadow-cyan-500/20">
            <Anchor className="h-5 w-5" />
          </div>
          <div>
            <div className="font-bold tracking-tight text-slate-100">{t.appName}</div>
            <div className="text-[10px] font-medium text-cyan-300/80">v2.0 File-First</div>
          </div>
        </div>
        {mobileNavOpen && (
          <button
            type="button"
            onClick={() => setMobileNavOpen(false)}
            className="rounded-lg p-1 text-slate-400 hover:bg-slate-800 hover:text-slate-200 lg:hidden"
            aria-label="Close navigation"
          >
            <X className="h-4 w-4" />
          </button>
        )}
      </div>

      {/* Active Environment Selector */}
      <div className="mb-4 rounded-xl border border-slate-800/90 bg-slate-950/80 p-2.5 text-xs">
        <div className="mb-1.5 flex items-center justify-between text-[10px] font-semibold uppercase tracking-wider text-slate-400">
          <span>{t.endpoints.activeEnvLabel}</span>
          {activeEndpoint && (
            <span className={activeEndpoint.status === 'online' ? 'seaport-badge-ok' : 'seaport-badge-warn'}>
              {activeEndpoint.status === 'online' && <span className="seaport-pulse-dot" />}
              {activeEndpoint.status}
            </span>
          )}
        </div>
        <select
          aria-label={t.endpoints.activeEnvLabel}
          className="seaport-input py-1.5 text-xs"
          value={activeEndpointId}
          onChange={(e) => setActiveEndpointId(e.target.value)}
        >
          <option value="">{t.endpoints.noneSelected}</option>
          {endpointsList.map((ep) => (
            <option key={ep.id} value={ep.id}>
              {ep.name} ({ep.group_name}){ep.portainer_conn_id ? ' [Portainer]' : ''}
            </option>
          ))}
        </select>
      </div>

      <nav className="flex-1 space-y-4 overflow-y-auto pr-0.5">
        {navGroups.map((group) => (
          <div key={group.label} className="space-y-1">
            <div className="px-2.5 text-[10px] font-semibold uppercase tracking-wider text-slate-400">
              {group.label}
            </div>
            {group.items.map((it) => {
              const active = page === it.key;
              return (
                <button
                  key={it.key}
                  type="button"
                  aria-current={active ? 'page' : undefined}
                  onMouseEnter={() => prefetchPage(it.key)}
                  onFocus={() => prefetchPage(it.key)}
                  onClick={() => navigateTo(it.key)}
                  className={`relative flex w-full items-center gap-2.5 rounded-xl px-3 py-2 text-xs font-medium transition focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-cyan-400/60 ${
                    active
                      ? 'bg-gradient-to-r from-cyan-500/20 to-sky-500/5 text-cyan-200 ring-1 ring-cyan-500/30'
                      : 'text-slate-400 hover:bg-slate-800/60 hover:text-slate-200'
                  }`}
                >
                  {active && <span className="absolute left-0 top-1.5 bottom-1.5 w-0.5 rounded-r bg-cyan-400" />}
                  {it.icon}
                  <span className="truncate">{it.label}</span>
                </button>
              );
            })}
          </div>
        ))}
      </nav>

      <div className="mt-4 space-y-2.5 border-t border-slate-800/80 pt-3.5 text-xs">
        <div className="flex items-center gap-2.5 px-1.5">
          <div className="flex h-7 w-7 shrink-0 items-center justify-center rounded-full border border-cyan-500/30 bg-cyan-500/15 font-mono text-xs font-bold text-cyan-300">
            {userInitial}
          </div>
          <div className="min-w-0">
            <div className="truncate text-xs font-medium text-slate-200">{meQ.data.name || 'Operator'}</div>
            <div className="truncate text-[10px] text-slate-400">{meQ.data.email}</div>
          </div>
        </div>
        <div className="flex gap-2">
          <button type="button" onClick={() => setLocale(locale === 'en' ? 'th' : 'en')} className="seaport-btn-secondary flex-1 py-1.5 text-xs">
            {locale === 'en' ? 'ไทย (TH)' : 'EN'}
          </button>
          <button
            type="button"
            onClick={logout}
            title={t.nav.logout}
            aria-label={t.nav.logout}
            className="seaport-btn-secondary px-2.5 py-1.5 text-rose-300 hover:border-rose-500/40"
          >
            <LogOut className="h-3.5 w-3.5" />
          </button>
        </div>
      </div>
    </>
  );

  return (
    <div className="seaport-canvas flex min-h-screen text-slate-100">
      <aside className="sticky top-0 hidden h-screen w-64 shrink-0 flex-col border-r border-slate-800/80 bg-slate-900/60 p-4 backdrop-blur-md lg:flex">
        {sidebarContent}
      </aside>

      {mobileNavOpen && (
        <div className="fixed inset-0 z-40 flex lg:hidden" role="dialog" aria-modal="true" aria-label="Navigation Menu">
          <div className="fixed inset-0 bg-slate-950/80 backdrop-blur-xs" onClick={() => setMobileNavOpen(false)} />
          <aside className="relative z-50 flex h-full w-72 max-w-[85vw] flex-col border-r border-slate-800 bg-slate-900 p-4 shadow-2xl">
            {sidebarContent}
          </aside>
        </div>
      )}

      <div className="flex min-w-0 flex-1 flex-col">
        <header className="sticky top-0 z-30 flex flex-wrap items-center justify-between gap-3 border-b border-slate-800/80 bg-slate-950/80 px-4 py-2.5 text-xs backdrop-blur-md sm:px-6">
          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              onClick={() => setMobileNavOpen(true)}
              className="seaport-btn-secondary px-2 py-1.5 lg:hidden"
              aria-label="Open navigation"
              aria-expanded={mobileNavOpen}
            >
              <Menu className="h-4 w-4" />
            </button>
            <div className="flex flex-wrap items-center gap-1 rounded-xl border border-slate-800/90 bg-slate-900/70 p-1">
              <select
                aria-label="Organization"
                className="rounded-lg bg-transparent px-2 py-1 text-xs font-medium text-slate-200 focus:outline-none focus-visible:ring-2 focus-visible:ring-cyan-400/60"
                value={orgId}
                onChange={(e) => {
                  setOrgId(e.target.value);
                  setProjectId('');
                  setEnvId('');
                  setActiveEndpointId('');
                }}
              >
                {(orgsQ.data || []).map((o) => (
                  <option key={o.id} value={o.id} className="bg-slate-900">
                    {o.name}
                  </option>
                ))}
              </select>
              <ChevronRight className="h-3.5 w-3.5 text-slate-500" />
              <select
                aria-label="Project"
                className="rounded-lg bg-transparent px-2 py-1 text-xs font-medium text-slate-200 focus:outline-none focus-visible:ring-2 focus-visible:ring-cyan-400/60"
                value={projectId}
                onChange={(e) => {
                  setProjectId(e.target.value);
                  setEnvId('');
                }}
              >
                {(projsQ.data || []).map((p) => (
                  <option key={p.id} value={p.id} className="bg-slate-900">
                    {p.name}
                  </option>
                ))}
              </select>
              <ChevronRight className="h-3.5 w-3.5 text-slate-500" />
              <select
                aria-label="Environment"
                className="rounded-lg bg-cyan-500/10 px-2 py-1 text-xs font-semibold text-cyan-300 focus:outline-none focus-visible:ring-2 focus-visible:ring-cyan-400/60"
                value={envId}
                onChange={(e) => setEnvId(e.target.value)}
              >
                {(envsQ.data || []).map((en) => (
                  <option key={en.id} value={en.id} className="bg-slate-900">
                    {en.name}
                  </option>
                ))}
              </select>
            </div>
          </div>

          <div className="flex items-center gap-2 font-mono text-[11px] text-slate-400">
            <button
              type="button"
              onClick={() => setCmdOpen(true)}
              className="flex items-center gap-2 rounded-xl border border-slate-800 bg-slate-900/90 px-3 py-1.5 text-slate-300 transition hover:border-cyan-500/40 hover:text-cyan-300 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-cyan-400/60"
              title="Open Command Palette (Ctrl+K)"
            >
              <Search className="h-3.5 w-3.5 text-cyan-400" />
              <span className="font-sans">{locale === 'th' ? 'ค้นหาด่วน' : 'Quick Jump'}</span>
              <kbd className="seaport-kbd">Ctrl+K</kbd>
            </button>
            <button
              type="button"
              onClick={() => setHelpOpen(true)}
              className="rounded-xl border border-slate-800 bg-slate-900/90 p-1.5 text-slate-400 transition hover:border-cyan-500/40 hover:text-cyan-300 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-cyan-400/60"
              title={t.shortcuts.title}
              aria-label={t.shortcuts.title}
            >
              <HelpCircle className="h-4 w-4" />
            </button>
            <span className="hidden rounded-xl border border-slate-800/80 bg-slate-900/60 px-2.5 py-1 text-[10px] text-slate-400 xl:inline-flex">
              DB: {setupQ.data.db_driver} | Root: {setupQ.data.default_stacks_dir}
            </span>
          </div>
        </header>

        <main className="flex-1 p-4 sm:p-6">
          <div className="mx-auto w-full max-w-[1600px]">
          <Suspense fallback={<PageSkeleton />}>
          {page === 'dashboard' && (
            <DashboardPage
              orgId={orgId}
              envId={envId}
              projectSlug={activeProj?.slug || 'default'}
              activeEndpoint={activeEndpoint}
              onSelectStack={(id) => {
                setSelectedStackId(id);
                navigateTo('stacks');
              }}
              onNavigate={(p) => navigateTo(p as PageKey)}
            />
          )}
          {page === 'architecture' && <ArchitecturePage orgId={orgId} onNavigate={(p) => navigateTo(p as PageKey)} />}
          {page === 'stacks' && (
            <StacksPage
              orgId={orgId}
              envId={envId}
              projectSlug={activeProj?.slug || 'default'}
              activeEndpoint={activeEndpoint}
              initialStackId={selectedStackId}
            />
          )}
          {page === 'resources' && (
            <ResourcesPage
              activeEndpoint={activeEndpoint}
              endpoints={endpointsList}
              onSelectEndpoint={(ep) => setActiveEndpointId(ep ? ep.id : '')}
              onManageEndpoints={() => navigateTo('endpoints')}
            />
          )}
          {page === 'projects' && <ProjectsPage orgId={orgId} projectId={projectId} envId={envId} />}
          {page === 'endpoints' && (
            <EndpointsPage
              orgId={orgId}
              activeEndpointId={activeEndpointId}
              publicURL={effectivePublicURL}
              onSelectEndpoint={(ep) => setActiveEndpointId(ep ? ep.id : '')}
              onOpenResources={(ep) => {
                setActiveEndpointId(ep.id);
                navigateTo('resources');
              }}
            />
          )}
          {page === 'nodes' && <NodesPage orgId={orgId} />}
          {page === 'registries' && <RegistriesPage orgId={orgId} />}
          {page === 'portainer' && (
            <PortainerBridgePage
              orgId={orgId}
              envId={envId}
              projectSlug={activeProj?.slug || 'default'}
              activeEndpoint={activeEndpoint}
              onTakeoverDone={() => navigateTo('stacks')}
              onOpenEndpoints={() => navigateTo('endpoints')}
            />
          )}
          {page === 'templates' && (
            <TemplatesPage
              orgId={orgId}
              envId={envId}
              projectSlug={activeProj?.slug || 'default'}
              activeEndpoint={activeEndpoint}
              onDeployed={(sid) => {
                setSelectedStackId(sid);
                navigateTo('stacks');
              }}
            />
          )}
          {page === 'settings' && <SettingsPage orgId={orgId} />}
          </Suspense>
          </div>
        </main>
      </div>
      {gChordActive && (
        <div className="fixed bottom-4 left-4 z-50 flex items-center gap-2 rounded-xl border border-cyan-500/40 bg-slate-900/95 px-3 py-2 text-xs text-cyan-200 shadow-2xl backdrop-blur-md">
          <kbd className="seaport-kbd">G</kbd>
          <span>{t.shortcuts.chordPrefix}</span>
          <span className="font-mono text-[10px] text-slate-400">D · A · S · R · E · P · N · G · B · T · ,</span>
        </div>
      )}
      <ShortcutHelpModal open={helpOpen} onClose={() => setHelpOpen(false)} />
      <CommandPalette
        open={cmdOpen}
        onClose={() => setCmdOpen(false)}
        pages={navItems.map((n) => ({ key: n.key, label: n.label }))}
        endpoints={endpointsList}
        stacks={paletteStacksQ.data || []}
        stacksLoading={paletteStacksQ.isFetching}
        onNavigatePage={(k) => navigateTo(k as PageKey)}
        onSelectEndpoint={(id) => {
          setActiveEndpointId(id);
          navigateTo('resources');
        }}
        onSelectStack={(sid) => {
          setSelectedStackId(sid);
          navigateTo('stacks');
        }}
        onToggleLocale={() => setLocale(locale === 'en' ? 'th' : 'en')}
        onOpenShortcuts={() => setHelpOpen(true)}
        onRefreshAll={() => {
          void queryClient.invalidateQueries();
        }}
      />
    </div>
  );
}

export function App() {
  return (
    <AppErrorBoundary>
      <QueryClientProvider client={queryClient}>
        <I18nProvider>
          <ToastProvider>
            <ConfirmProvider>
              <Shell />
            </ConfirmProvider>
          </ToastProvider>
        </I18nProvider>
      </QueryClientProvider>
    </AppErrorBoundary>
  );
}

export default App;
