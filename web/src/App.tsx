import { useEffect, useState } from 'react';
import { QueryClient, QueryClientProvider, useQuery } from '@tanstack/react-query';
import { Anchor, ArrowRightLeft, Box, FolderKanban, Globe, LayoutDashboard, Layers, LogOut, Rocket, Server, Settings } from 'lucide-react';
import { apiFetch, type EndpointItem, type Environment, type Organization, type Project, type SetupStatus } from './api/client';
import { I18nProvider, useI18n } from './i18n';
import { DashboardPage } from './pages/DashboardPage';
import { EndpointsPage } from './pages/EndpointsPage';
import { LoginPage } from './pages/LoginPage';
import { NodesPage } from './pages/NodesPage';
import { PortainerBridgePage } from './pages/PortainerBridgePage';
import { ProjectsPage } from './pages/ProjectsPage';
import { ResourcesPage } from './pages/ResourcesPage';
import { SettingsPage } from './pages/SettingsPage';
import { SetupWizardPage } from './pages/SetupWizardPage';
import { StacksPage } from './pages/StacksPage';
import { TemplatesPage } from './pages/TemplatesPage';

const queryClient = new QueryClient();

type PageKey = 'dashboard' | 'stacks' | 'resources' | 'projects' | 'nodes' | 'endpoints' | 'portainer' | 'templates' | 'settings';

function initialPageFromLocation(): PageKey {
  const path = window.location.pathname.toLowerCase();
  const hash = window.location.hash.toLowerCase();
  if (path.startsWith('/endpoints') || hash.includes('/endpoints')) return 'endpoints';
  return 'dashboard';
}

function Shell() {
  const { t, locale, setLocale } = useI18n();
  const [page, setPage] = useState<PageKey>(initialPageFromLocation);
  const [selectedStackId, setSelectedStackId] = useState<string>('');
  const [orgId, setOrgId] = useState('');
  const [projectId, setProjectId] = useState('');
  const [envId, setEnvId] = useState('');
  const [activeEndpointId, setActiveEndpointId] = useState('');

  const setupQ = useQuery({ queryKey: ['setup_status'], queryFn: () => apiFetch<SetupStatus>('/api/v1/setup/status') });
  const meQ = useQuery({
    queryKey: ['me'],
    queryFn: () => apiFetch<{ sub: string; email: string; name: string }>('/api/v1/auth/me'),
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
    const targetPath = nextPage === 'endpoints' ? '/endpoints' : '/';
    if (window.location.pathname !== targetPath) {
      window.history.replaceState(null, '', targetPath);
    }
  }

  if (setupQ.isLoading) {
    return <div className="flex min-h-screen items-center justify-center bg-slate-950 text-sm text-slate-400">Loading Compose Seaport...</div>;
  }

  if (setupQ.data && !setupQ.data.initialized) {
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

  if (meQ.isError || !meQ.data) {
    return (
      <LoginPage
        status={setupQ.data!}
        onSuccess={() => {
          void meQ.refetch();
        }}
      />
    );
  }

  const activeProj = (projsQ.data || []).find((p) => p.id === projectId);
  const endpointsList = endpointsQ.data || [];
  const activeEndpoint = endpointsList.find((ep) => ep.id === activeEndpointId) || null;

  const navItems: Array<{ key: PageKey; label: string; icon: React.ReactNode }> = [
    { key: 'dashboard', label: t.nav.dashboard, icon: <LayoutDashboard className="h-4 w-4" /> },
    { key: 'stacks', label: t.nav.stacks, icon: <Layers className="h-4 w-4" /> },
    { key: 'resources', label: t.nav.resources, icon: <Box className="h-4 w-4" /> },
    { key: 'projects', label: t.nav.projects, icon: <FolderKanban className="h-4 w-4" /> },
    { key: 'endpoints', label: t.nav.endpoints, icon: <Globe className="h-4 w-4" /> },
    { key: 'nodes', label: t.nav.nodes, icon: <Server className="h-4 w-4" /> },
    { key: 'portainer', label: t.nav.portainer, icon: <ArrowRightLeft className="h-4 w-4" /> },
    { key: 'templates', label: t.nav.templates, icon: <Rocket className="h-4 w-4" /> },
    { key: 'settings', label: t.nav.settings, icon: <Settings className="h-4 w-4" /> },
  ];

  async function logout() {
    await apiFetch('/api/v1/auth/logout', { method: 'POST' });
    localStorage.removeItem('seaport_token');
    void queryClient.clear();
    window.location.reload();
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
            <div className="text-[10px] text-slate-400">v1.0 File-First</div>
          </div>
        </div>

        {/* Active Environment Selector (Portainer-style Sidebar Switcher) */}
        <div className="mb-4 rounded-xl border border-slate-800 bg-slate-950/80 p-2.5 text-xs">
          <div className="mb-1 flex items-center justify-between text-[10px] font-semibold uppercase tracking-wider text-slate-400">
            <span>{t.endpoints.activeEnvLabel}</span>
            {activeEndpoint && (
              <span
                className={`rounded-full px-1.5 py-0.2 ${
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
            <button type="button" onClick={logout} className="seaport-btn-secondary px-2.5 py-1.5 text-rose-300">
              <LogOut className="h-3.5 w-3.5" />
            </button>
          </div>
        </div>
      </aside>

      <div className="flex flex-1 flex-col overflow-x-hidden">
        <header className="flex flex-wrap items-center justify-between gap-3 border-b border-slate-800/80 bg-slate-900/30 px-6 py-3 text-xs">
          <div className="flex flex-wrap items-center gap-2">
            <select className="seaport-input w-auto py-1" value={orgId} onChange={(e) => { setOrgId(e.target.value); setProjectId(''); setEnvId(''); }}>
              {(orgsQ.data || []).map((o) => <option key={o.id} value={o.id}>{o.name}</option>)}
            </select>
            <span className="text-slate-600">/</span>
            <select className="seaport-input w-auto py-1" value={projectId} onChange={(e) => { setProjectId(e.target.value); setEnvId(''); }}>
              {(projsQ.data || []).map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
            </select>
            <span className="text-slate-600">/</span>
            <select className="seaport-input w-auto py-1" value={envId} onChange={(e) => setEnvId(e.target.value)}>
              {(envsQ.data || []).map((en) => <option key={en.id} value={en.id}>{en.name}</option>)}
            </select>
          </div>
          <div className="font-mono text-[11px] text-slate-400">
            DB: {setupQ.data?.db_driver} | Root: {setupQ.data?.default_stacks_dir}
          </div>
        </header>

        <main className="flex-1 p-6">
          {page === 'dashboard' && (
            <DashboardPage
              envId={envId}
              projectSlug={activeProj?.slug || 'default'}
              onSelectStack={(id) => {
                setSelectedStackId(id);
                navigateTo('stacks');
              }}
            />
          )}
          {page === 'stacks' && <StacksPage envId={envId} projectSlug={activeProj?.slug || 'default'} initialStackId={selectedStackId} />}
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
              onSelectEndpoint={(ep) => setActiveEndpointId(ep ? ep.id : '')}
              onOpenResources={(ep) => {
                setActiveEndpointId(ep.id);
                navigateTo('resources');
              }}
            />
          )}
          {page === 'nodes' && <NodesPage orgId={orgId} />}
          {page === 'portainer' && (
            <PortainerBridgePage
              orgId={orgId}
              envId={envId}
              projectSlug={activeProj?.slug || 'default'}
              onTakeoverDone={() => navigateTo('stacks')}
              onOpenEndpoints={() => navigateTo('endpoints')}
            />
          )}
          {page === 'templates' && (
            <TemplatesPage
              envId={envId}
              projectSlug={activeProj?.slug || 'default'}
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
    <QueryClientProvider client={queryClient}>
      <I18nProvider>
        <Shell />
      </I18nProvider>
    </QueryClientProvider>
  );
}

export default App;
