import React, { useEffect, useState } from 'react';
import { QueryClient, QueryClientProvider, useQuery } from '@tanstack/react-query';
import { Anchor, ArrowRightLeft, Box, FolderKanban, Globe, KeyRound, LayoutDashboard, Layers, LogOut, RefreshCw, Rocket, Server, Settings } from 'lucide-react';
import { apiFetch, type EndpointItem, type Environment, type Organization, type Project, type SetupStatus } from './api/client';
import { I18nProvider, useI18n } from './i18n';
import { DashboardPage } from './pages/DashboardPage';
import { EndpointsPage } from './pages/EndpointsPage';
import { LoginPage } from './pages/LoginPage';
import { NodesPage } from './pages/NodesPage';
import { PortainerBridgePage } from './pages/PortainerBridgePage';
import { ProjectsPage } from './pages/ProjectsPage';
import { RegistriesPage } from './pages/RegistriesPage';
import { ResourcesPage } from './pages/ResourcesPage';
import { SettingsPage } from './pages/SettingsPage';
import { SetupWizardPage } from './pages/SetupWizardPage';
import { StacksPage } from './pages/StacksPage';
import { TemplatesPage } from './pages/TemplatesPage';

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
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

type PageKey = 'dashboard' | 'stacks' | 'resources' | 'projects' | 'nodes' | 'endpoints' | 'registries' | 'portainer' | 'templates' | 'settings';

const PAGE_PATHS: Record<PageKey, string> = {
  dashboard: '/',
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

  useEffect(() => {
    const onPopState = () => setPage(pageFromLocation());
    window.addEventListener('popstate', onPopState);
    return () => window.removeEventListener('popstate', onPopState);
  }, []);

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

  useEffect(() => {
    if (!orgId && orgsQ.data && orgsQ.data.length > 0) setOrgId(orgsQ.data[0].id);
  }, [orgsQ.data, orgId]);

  useEffect(() => {
    if (!projectId && projsQ.data && projsQ.data.length > 0) setProjectId(projsQ.data[0].id);
  }, [projsQ.data, projectId]);

  useEffect(() => {
    if (!envId && envsQ.data && envsQ.data.length > 0) setEnvId(envsQ.data[0].id);
  }, [envsQ.data, envId]);

  useEffect(() => {
    if (!activeEndpointId && endpointsQ.data && endpointsQ.data.length > 0) {
      setActiveEndpointId(endpointsQ.data[0].id);
    }
  }, [endpointsQ.data, activeEndpointId]);

  function navigateTo(nextPage: PageKey) {
    setPage(nextPage);
    const targetPath = PAGE_PATHS[nextPage] || '/';
    if (window.location.pathname !== targetPath) {
      window.history.pushState(null, '', targetPath);
    }
  }

  if (setupQ.isLoading) {
    return <div className="flex min-h-screen items-center justify-center bg-slate-950 text-sm text-slate-400">Loading Compose Seaport...</div>;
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
      <SetupWizardPage
        status={setupQ.data}
        onComplete={() => {
          void setupQ.refetch();
          void meQ.refetch();
        }}
      />
    );
  }

  if (meQ.isLoading) {
    return <div className="flex min-h-screen items-center justify-center bg-slate-950 text-sm text-slate-400">Checking session...</div>;
  }

  if (meQ.isError || !meQ.data) {
    return (
      <LoginPage
        status={setupQ.data}
        onSuccess={() => {
          void meQ.refetch();
        }}
      />
    );
  }

  const activeProj = (projsQ.data || []).find((p) => p.id === projectId);
  const endpointsList = endpointsQ.data || [];
  const activeEndpoint = endpointsList.find((ep) => ep.id === activeEndpointId) || null;
  const effectivePublicURL = resolveEffectivePublicURL(setupQ.data.public_url);

  const navItems: Array<{ key: PageKey; label: string; icon: React.ReactNode }> = [
    { key: 'dashboard', label: t.nav.dashboard, icon: <LayoutDashboard className="h-4 w-4" /> },
    { key: 'stacks', label: t.nav.stacks, icon: <Layers className="h-4 w-4" /> },
    { key: 'resources', label: t.nav.resources, icon: <Box className="h-4 w-4" /> },
    { key: 'projects', label: t.nav.projects, icon: <FolderKanban className="h-4 w-4" /> },
    { key: 'endpoints', label: t.nav.endpoints, icon: <Globe className="h-4 w-4" /> },
    { key: 'registries', label: t.nav.registries, icon: <KeyRound className="h-4 w-4" /> },
    { key: 'nodes', label: t.nav.nodes, icon: <Server className="h-4 w-4" /> },
    { key: 'portainer', label: t.nav.portainer, icon: <ArrowRightLeft className="h-4 w-4" /> },
    { key: 'templates', label: t.nav.templates, icon: <Rocket className="h-4 w-4" /> },
    { key: 'settings', label: t.nav.settings, icon: <Settings className="h-4 w-4" /> },
  ];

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

  return (
    <div className="flex min-h-screen bg-slate-950 text-slate-100">
      <aside className="flex w-64 shrink-0 flex-col border-r border-slate-800/80 bg-slate-900/50 p-4">
        <div className="mb-6 flex items-center gap-2.5 px-2">
          <div className="flex h-9 w-9 items-center justify-center rounded-xl bg-cyan-500/15 text-cyan-400">
            <Anchor className="h-5 w-5" />
          </div>
          <div>
            <div className="font-bold tracking-tight text-slate-100">{t.appName}</div>
            <div className="text-[10px] text-slate-400">v1.5 File-First</div>
          </div>
        </div>

        {/* Active Environment Selector (Portainer-style Sidebar Switcher) */}
        <div className="mb-4 rounded-xl border border-slate-800 bg-slate-950/80 p-2.5 text-xs">
          <div className="mb-1 flex items-center justify-between text-[10px] font-semibold uppercase tracking-wider text-slate-400">
            <span>{t.endpoints.activeEnvLabel}</span>
            {activeEndpoint && (
              <span
                className={`rounded-full px-1.5 py-0.5 ${
                  activeEndpoint.status === 'online' ? 'bg-emerald-500/20 text-emerald-300' : 'bg-amber-500/20 text-amber-300'
                }`}
              >
                {activeEndpoint.status}
              </span>
            )}
          </div>
          <select
            className="seaport-input py-1 text-xs"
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

        <nav className="flex-1 space-y-1">
          {navItems.map((it) => (
            <button
              key={it.key}
              type="button"
              onClick={() => navigateTo(it.key)}
              className={`flex w-full items-center gap-2.5 rounded-lg px-3 py-2 text-xs font-medium transition ${
                page === it.key ? 'bg-cyan-500/15 text-cyan-300' : 'text-slate-400 hover:bg-slate-800/60 hover:text-slate-200'
              }`}
            >
              {it.icon}
              <span>{it.label}</span>
            </button>
          ))}
        </nav>

        <div className="mt-4 space-y-2 border-t border-slate-800 pt-4 text-xs">
          <div className="truncate px-2 text-slate-400">{meQ.data.email}</div>
          <div className="flex gap-2">
            <button type="button" onClick={() => setLocale(locale === 'en' ? 'th' : 'en')} className="seaport-btn-secondary flex-1 py-1.5 text-xs">
              {locale === 'en' ? 'ไทย (TH)' : 'EN'}
            </button>
            <button
              type="button"
              onClick={logout}
              title={t.nav.logout}
              aria-label={t.nav.logout}
              className="seaport-btn-secondary px-2.5 py-1.5 text-rose-300"
            >
              <LogOut className="h-3.5 w-3.5" />
            </button>
          </div>
        </div>
      </aside>

      <div className="flex flex-1 flex-col overflow-x-hidden">
        <header className="flex flex-wrap items-center justify-between gap-3 border-b border-slate-800/80 bg-slate-900/30 px-6 py-3 text-xs">
          <div className="flex flex-wrap items-center gap-2">
            <select
              className="seaport-input w-auto py-1"
              value={orgId}
              onChange={(e) => {
                setOrgId(e.target.value);
                setProjectId('');
                setEnvId('');
                setActiveEndpointId('');
              }}
            >
              {(orgsQ.data || []).map((o) => (
                <option key={o.id} value={o.id}>
                  {o.name}
                </option>
              ))}
            </select>
            <span className="text-slate-600">/</span>
            <select
              className="seaport-input w-auto py-1"
              value={projectId}
              onChange={(e) => {
                setProjectId(e.target.value);
                setEnvId('');
              }}
            >
              {(projsQ.data || []).map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </select>
            <span className="text-slate-600">/</span>
            <select className="seaport-input w-auto py-1" value={envId} onChange={(e) => setEnvId(e.target.value)}>
              {(envsQ.data || []).map((en) => (
                <option key={en.id} value={en.id}>
                  {en.name}
                </option>
              ))}
            </select>
          </div>
          <div className="font-mono text-[11px] text-slate-400">
            DB: {setupQ.data.db_driver} | Root: {setupQ.data.default_stacks_dir}
          </div>
        </header>

        <main className="flex-1 p-6">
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
            />
          )}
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
        </main>
      </div>
    </div>
  );
}

export function App() {
  return (
    <AppErrorBoundary>
      <QueryClientProvider client={queryClient}>
        <I18nProvider>
          <Shell />
        </I18nProvider>
      </QueryClientProvider>
    </AppErrorBoundary>
  );
}

export default App;
