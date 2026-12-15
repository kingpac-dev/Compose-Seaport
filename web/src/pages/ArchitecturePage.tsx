import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import {
  Activity,
  ArrowLeftRight,
  ArrowRight,
  Cpu,
  Database,
  Gauge,
  GitBranch,
  Globe,
  HardDrive,
  Lock,
  Network,
  RefreshCw,
  Rocket,
  Server,
  ShieldCheck,
  Terminal,
  Workflow,
} from 'lucide-react';
import { apiFetch, type NodeItem, type ProxyRouteItem, type StackItem } from '../api/client';
import { useI18n } from '../i18n';

interface Props {
  orgId: string;
  onNavigate: (page: string) => void;
}

type CategoryKey = 'all' | 'networking' | 'storage' | 'async' | 'reliability';
type FlowKey = 'rollout' | 'tunnel' | 'vault';

interface ConceptPillar {
  id: string;
  category: Exclude<CategoryKey, 'all'>;
  title: string;
  subtitle: string;
  liveMetric: string;
  tradeoff: string;
  implementation: string;
  targetPage: string;
  targetLabel: string;
  icon: React.ReactNode;
}

const FLOWS: Record<
  FlowKey,
  {
    label: string;
    summary: string;
    steps: Array<{ step: string; title: string; detail: string; badge: string }>;
  }
> = {
  rollout: {
    label: 'Zero-Downtime Rollout (4-Step)',
    summary: 'Non-swarm single-host & multi-host rolling update with pre-flight health checks and atomic edge cutover.',
    steps: [
      {
        step: '01',
        title: 'Parallel Pre-Pull & Start',
        detail: 'Pull new images & boot candidate containers without stopping active traffic containers.',
        badge: 'Double-Capacity Window',
      },
      {
        step: '02',
        title: 'Healthcheck Readiness Gate',
        detail: 'Poll container/HTTP readiness probes; abort immediately before traffic shift if unhealthy.',
        badge: 'Fail-Closed Gate',
      },
      {
        step: '03',
        title: 'Atomic L7 Cutover',
        detail: 'Reload Caddy loopback Admin API (127.0.0.1:2019) or Traefik file provider atomically.',
        badge: 'Zero Dropped Req',
      },
      {
        step: '04',
        title: 'Graceful Drain & Cleanup',
        detail: 'Drain in-flight connections, stop previous containers, or auto-rollback on regression.',
        badge: 'Auto-Rollback Ready',
      },
    ],
  },
  tunnel: {
    label: 'Outbound NAT-Safe mTLS Tunnel',
    summary: 'Zone 2 Runtime & Zone 3 Build Agents initiate outbound connections — zero inbound firewall holes on workers.',
    steps: [
      {
        step: '01',
        title: 'One-Time Join Token Enrollment',
        detail: 'Worker presents scoped spt_* join token over TLS to Ed25519 Internal CA.',
        badge: 'Short-Lived Mint',
      },
      {
        step: '02',
        title: 'TLS 1.3 Mutual Auth + SANs',
        detail: 'Verify SANs & Ed25519 client certificate pinned to org/node identity on :8443.',
        badge: 'mTLS Pinned',
      },
      {
        step: '03',
        title: 'Yamux Stream Multiplexing',
        detail: 'Multiplex concurrent JSON-RPC 2.0 calls over one long-lived TCP session cleanly.',
        badge: 'No Head-of-Line',
      },
      {
        step: '04',
        title: 'Binary PTY & SSE Streaming',
        detail: 'Frame interactive terminal data (0x00) & window resize (0x01) + live SSE log resume.',
        badge: 'Full Duplex Frames',
      },
    ],
  },
  vault: {
    label: 'Envelope Vault KEK → DEK Flow',
    summary: 'Per-organization AES-256-GCM data encryption keys isolate tenants and enable zero-downtime key rotation.',
    steps: [
      {
        step: '01',
        title: 'Master KEK Root',
        detail: '32-byte SEAPORT_MASTER_KEK stays strictly in memory/env — never persisted to DB.',
        badge: 'Root of Trust',
      },
      {
        step: '02',
        title: 'Per-Tenant DEK Wrapping',
        detail: 'Each organization owns its own 256-bit DEK sealed by KEK inside org_deks.',
        badge: 'Blast Radius = 1 Org',
      },
      {
        step: '03',
        title: 'Unique Nonce Per Secret',
        detail: 'AES-256-GCM encrypts secrets & stack_revisions .env with fresh random nonces.',
        badge: 'Authenticated Enc',
      },
      {
        step: '04',
        title: 'In-Place Key Rotation & Redaction',
        detail: 'Rotate DEK increments key_version while Log Redactor strips secrets from all outputs.',
        badge: 'Zero Plaintext Leak',
      },
    ],
  },
};

export function ArchitecturePage({ orgId, onNavigate }: Props) {
  const { locale } = useI18n();
  const isTH = locale === 'th';
  const [category, setCategory] = useState<CategoryKey>('all');
  const [activeFlow, setActiveFlow] = useState<FlowKey>('rollout');

  const orgQS = orgId ? `?org_id=${encodeURIComponent(orgId)}` : '';

  const sysQ = useQuery({
    queryKey: ['arch_sys_status'],
    queryFn: () =>
      apiFetch<{
        version: string;
        go_version: string;
        goroutines: number;
        heap_alloc_mb: number;
        connected_agents: number;
        db_driver: string;
        uptime_sec: number;
      }>('/api/v1/system/status'),
    retry: false,
  });

  const nodesQ = useQuery({
    queryKey: ['arch_nodes', orgId],
    queryFn: () => apiFetch<NodeItem[]>(`/api/v1/nodes${orgQS}`),
  });

  const stacksQ = useQuery({
    queryKey: ['arch_stacks', orgId],
    queryFn: () => apiFetch<StackItem[]>(`/api/v1/stacks${orgQS}`),
  });

  const jobsQ = useQuery({
    queryKey: ['arch_jobs', orgId],
    queryFn: () => apiFetch<Array<{ id: string; state: string }>>(`/api/v1/jobs${orgQS}`),
  });

  const routesQ = useQuery({
    queryKey: ['arch_routes', orgId],
    queryFn: () => apiFetch<ProxyRouteItem[]>(`/api/v1/proxy/routes${orgQS}`),
  });

  const postureQ = useQuery({
    queryKey: ['arch_posture', orgId],
    queryFn: () => apiFetch<{ score: number; grade: string }>(`/api/v1/security/posture?org_id=${encodeURIComponent(orgId)}`),
    enabled: !!orgId,
    retry: false,
  });

  const quotasQ = useQuery({
    queryKey: ['arch_quotas', orgId],
    queryFn: () =>
      apiFetch<{ max_stacks: number; current_stacks: number; utilization_pct: number }>(
        `/api/v1/orgs/${encodeURIComponent(orgId)}/quotas`,
      ),
    enabled: !!orgId,
    retry: false,
  });

  const nodes = nodesQ.data || [];
  const onlineNodes = nodes.filter((n) => n.status === 'online').length;
  const stacks = stacksQ.data || [];
  const jobs = jobsQ.data || [];
  const activeJobs = jobs.filter((j) => j.state === 'queued' || j.state === 'running').length;
  const routes = routesQ.data || [];

  const pillars: ConceptPillar[] = [
    {
      id: 'lb-proxy',
      category: 'networking',
      title: '1. Reverse Proxy & L7 Load Balancing',
      subtitle: 'Edge TLS, geo-failover & health-gated upstream pools',
      liveMetric: `${routes.length} active routes`,
      tradeoff: 'Centralizing TLS termination & L7 routing simplifies upstream failover but must isolate the proxy control socket.',
      implementation: 'Caddy v2 Admin API bound strictly to loopback (127.0.0.1:2019) + Traefik v3 via wollomatic/socket-proxy with round_robin & failover addresses.',
      targetPage: 'projects',
      targetLabel: 'Open Proxy Routes',
      icon: <Globe className="h-4 w-4 text-cyan-400" />,
    },
    {
      id: 'mtls-yamux',
      category: 'networking',
      title: '2. Outbound Zero-Trust Multiplexing',
      subtitle: 'NAT-safe reverse dialer & multiplexed RPC streams',
      liveMetric: `${sysQ.data ? sysQ.data.connected_agents : onlineNodes} online endpoints`,
      tradeoff: 'Opening inbound ports on edge workers creates firewall risk; polling adds latency. Multiplexing multiple RPCs on one TCP stream avoids connection storms.',
      implementation: 'Workers establish outbound TLS 1.3 mTLS (Ed25519 Internal CA) on :8443 multiplexed by hashicorp/yamux with 0x00/0x01 binary PTY frames.',
      targetPage: 'nodes',
      targetLabel: 'Manage Tunnel Nodes',
      icon: <ArrowLeftRight className="h-4 w-4 text-sky-400" />,
    },
    {
      id: 'file-first-wal',
      category: 'storage',
      title: '3. Storage Engines & Single Source of Truth',
      subtitle: 'Kernel-confined /opt/stacks + Dual SQLite WAL / Postgres 16',
      liveMetric: `${stacks.length} stacks • ${sysQ.data?.db_driver || 'wal'}`,
      tradeoff: 'Pure DB state causes lock-in & CLI mismatch; raw host writes risk path escapes. Both must stay reconciled cleanly.',
      implementation: 'os.OpenRoot confines disk I/O in /opt/stacks/<project>/<stack>/ while SHA-256 drift detection syncs host CLI edits back to encrypted stack_revisions.',
      targetPage: 'stacks',
      targetLabel: 'Open Stacks & Drift',
      icon: <HardDrive className="h-4 w-4 text-emerald-400" />,
    },
    {
      id: 'fifo-queue',
      category: 'async',
      title: '4. Transactional Job Queue & FIFO Partitions',
      subtitle: 'Redis-free atomic leases & per-stack concurrency locks',
      liveMetric: `${activeJobs} active / ${jobs.length} total jobs`,
      tradeoff: 'External brokers raise operational overhead; naive goroutines allow concurrent race conditions on the same Compose project.',
      implementation: 'SQLite BEGIN IMMEDIATE leases + Postgres 16 river SKIP LOCKED partition jobs cleanly by node_id:stack_id.',
      targetPage: 'projects',
      targetLabel: 'Inspect Job Queue',
      icon: <Workflow className="h-4 w-4 text-amber-400" />,
    },
    {
      id: 'rolling-cordon',
      category: 'reliability',
      title: '5. Zero-Downtime Rollout & Circuit Cordon',
      subtitle: '4-Step Parallel Start -> Readiness Gate -> Cutover -> Drain',
      liveMetric: `${onlineNodes}/${nodes.length} nodes schedulable`,
      tradeoff: 'In-place container recreation causes downtime; blind parallelism risks routing to broken processes or overloaded maintenance hosts.',
      implementation: 'Pre-flight checks + healthcheck gate before atomic cutover with automatic rollback, paired with HTTP 409 node maintenance cordons.',
      targetPage: 'nodes',
      targetLabel: 'Check Node Cordons',
      icon: <Rocket className="h-4 w-4 text-cyan-300" />,
    },
    {
      id: 'defense-vault',
      category: 'reliability',
      title: '6. Defense-in-Depth & Envelope Vault',
      subtitle: 'KEK → Tenant DEK → Secret AES-256-GCM & Zero Shell Exec',
      liveMetric: postureQ.data ? `Grade ${postureQ.data.grade} (${postureQ.data.score}/100)` : 'AES-256-GCM',
      tradeoff: 'Shell wrappers invite CWE-78 command injection; single global keys widen compromise blast radius across tenants.',
      implementation: 'Zero sh -c AST enforcement (tests/security), SSRF URL validator, longest-first secret redactor, and per-org rotatable Tenant DEKs.',
      targetPage: 'settings',
      targetLabel: 'Open Posture Scorecard',
      icon: <ShieldCheck className="h-4 w-4 text-emerald-400" />,
    },
    {
      id: 'rbac-rate-limit',
      category: 'reliability',
      title: '7. Multi-Tenant RBAC & Rate Limiting',
      subtitle: 'Sliding-window 429 protection + Casbin (org, project, env)',
      liveMetric: 'CWE-639 Tenant Isolation',
      tradeoff: 'Coarse global admin roles leak cross-tenant resources (IDOR); unthrottled auth endpoints invite credential stuffing.',
      implementation: 'Casbin domain RBAC + per-endpoint Manage access policies + sliding-window login rate limiter returning 429 Retry-After.',
      targetPage: 'endpoints',
      targetLabel: 'Endpoint Access Policies',
      icon: <Lock className="h-4 w-4 text-rose-300" />,
    },
    {
      id: 'streaming-obs',
      category: 'async',
      title: '8. Backpressure Streaming & Telemetry',
      subtitle: 'Virtualized SSE logs (Last-Event-ID) + cgroups v2 sampling',
      liveMetric: sysQ.data ? `${sysQ.data.goroutines} goroutines` : 'SSE + cgroups v2',
      tradeoff: 'Rendering 100k unbounded DOM log nodes freezes browsers; missing resume offsets lose logs on reconnect.',
      implementation: '8-byte Docker stdcopy demux, pure text-node @tanstack/react-virtual rendering, Last-Event-ID replay, and 30-day Shmem/CFS telemetry.',
      targetPage: 'resources',
      targetLabel: 'Inspect Live Streams',
      icon: <Terminal className="h-4 w-4 text-sky-300" />,
    },
    {
      id: 'quotas-finops',
      category: 'async',
      title: '9. Resource Quotas & FinOps Right-Sizing',
      subtitle: 'Tenant stack ceilings + Prometheus /api/v1/metrics',
      liveMetric: quotasQ.data
        ? `${quotasQ.data.current_stacks}/${quotasQ.data.max_stacks} stacks (${quotasQ.data.utilization_pct}%)`
        : 'Org Quotas + 30d FinOps',
      tradeoff: 'Unbounded multi-tenant growth exhausts shared hosts while over-provisioned memory wastes compute budget.',
      implementation: 'Enforced max_stacks quota API with live utilization bars plus 30-day p95 memory/CPU right-sizing recommendations.',
      targetPage: 'projects',
      targetLabel: 'Manage Org Quotas',
      icon: <Gauge className="h-4 w-4 text-amber-300" />,
    },
    {
      id: 'iac-snapshots',
      category: 'storage',
      title: '10. DR Snapshots & IaC Portability',
      subtitle: 'Sanitized Full-Org JSON + OpenTofu/Terraform .tf & GitOps',
      liveMetric: `Control Plane v${sysQ.data?.version || '2.0.0'}`,
      tradeoff: 'Database dumps alone are fragile across engines, yet naive exports risk leaking embedded .env secrets or webhook tokens.',
      implementation: 'Zero-secret Org Snapshots, round-trip Stack Export/Import bundles, HMAC-SHA256 GitOps webhooks, and reproducible .tf exports.',
      targetPage: 'settings',
      targetLabel: 'Export Snapshot / HCL',
      icon: <GitBranch className="h-4 w-4 text-indigo-300" />,
    },
  ];

  const visiblePillars = category === 'all' ? pillars : pillars.filter((p) => p.category === category);
  const flow = FLOWS[activeFlow];

  return (
    <div className="space-y-6">
      {/* Executive Architectural Hero */}
      <section className="seaport-card seaport-grid-bg relative overflow-hidden p-6">
        <div className="flex flex-wrap items-start justify-between gap-4">
          <div className="max-w-3xl space-y-2">
            <div className="inline-flex items-center gap-2 rounded-full border border-cyan-500/30 bg-cyan-500/10 px-3 py-1 text-[11px] font-medium text-cyan-300">
              <Cpu className="h-3.5 w-3.5" />
              {isTH ? 'สถาปัตยกรรมระบบและพิมพ์เขียววิศวกรรม' : 'Systems Architecture & Engineering Blueprint'}
            </div>
            <h2 className="text-2xl font-bold tracking-tight text-slate-50">
              {isTH ? 'สถาปัตยกรรม Control Plane แบบ 3-Zone Hybrid และ System Design' : '3-Zone Hybrid Control Plane & System Design Architecture'}
            </h2>
            <p className="text-sm text-slate-400">
              {isTH
                ? 'แสดงหลักการวิศวกรรมระบบแบบกระจายที่ Compose Seaport ใช้จริง — การแยก Control/Data Plane, Outbound mTLS, File-First Sync, Queue Partitioning และ Envelope Vault'
                : 'Visualizing how Compose Seaport applies core distributed-systems principles — control/data plane separation, outbound mTLS multiplexing, File-First disk reconciliation, transactional queues, and envelope cryptography.'}
            </p>
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              onClick={() => {
                void sysQ.refetch();
                void nodesQ.refetch();
                void stacksQ.refetch();
                void jobsQ.refetch();
                void routesQ.refetch();
                void postureQ.refetch();
                void quotasQ.refetch();
              }}
              className="seaport-btn-secondary py-1.5 text-xs"
            >
              <RefreshCw className={`h-3.5 w-3.5 ${sysQ.isFetching || nodesQ.isFetching ? 'animate-spin' : ''}`} />
              {isTH ? 'อัปเดตสัญญาณสด' : 'Refresh Live Signals'}
            </button>
            <button type="button" onClick={() => onNavigate('stacks')} className="seaport-btn-primary py-1.5 text-xs">
              {isTH ? 'เปิด Web IDE' : 'Open Web IDE'} <ArrowRight className="h-3.5 w-3.5" />
            </button>
          </div>
        </div>

        {/* Live 3-Zone Hybrid Topology Strip */}
        <div className="mt-6 grid grid-cols-1 items-stretch gap-4 xl:grid-cols-11">
          {/* Zone 1 */}
          <div className="rounded-2xl border border-cyan-500/30 bg-slate-950/85 p-4 xl:col-span-4">
            <div className="flex items-center justify-between">
              <span className="seaport-badge-info">Zone 1 • Control Plane</span>
              <span className="font-mono text-[11px] text-slate-400 tabular-nums">
                {sysQ.data ? `v${sysQ.data.version} • ${sysQ.data.heap_alloc_mb} MB` : 'Embedded Go Binary'}
              </span>
            </div>
            <div className="mt-3 text-sm font-semibold text-slate-100">Governance, Scheduler &amp; Envelope Vault</div>
            <div className="mt-3 grid grid-cols-2 gap-2 text-[11px] text-slate-300">
              <div className="rounded-lg border border-slate-800 bg-slate-900/70 px-2.5 py-2">
                <div className="text-slate-400">Storage Engine</div>
                <div className="mt-0.5 font-mono font-semibold">{sysQ.data?.db_driver || 'sqlite / pg16'}</div>
              </div>
              <div className="rounded-lg border border-slate-800 bg-slate-900/70 px-2.5 py-2">
                <div className="text-slate-400">Security Posture</div>
                <div className="mt-0.5 font-mono font-semibold text-emerald-300">
                  {postureQ.data ? `Grade ${postureQ.data.grade} (${postureQ.data.score}/100)` : 'AES-256-GCM'}
                </div>
              </div>
              <div className="rounded-lg border border-slate-800 bg-slate-900/70 px-2.5 py-2">
                <div className="text-slate-400">Job Queue</div>
                <div className="mt-0.5 font-mono font-semibold tabular-nums">{activeJobs} active / {jobs.length} jobs</div>
              </div>
              <div className="rounded-lg border border-slate-800 bg-slate-900/70 px-2.5 py-2">
                <div className="text-slate-400">Proxy Routes</div>
                <div className="mt-0.5 font-mono font-semibold tabular-nums">{routes.length} Active Edge</div>
              </div>
            </div>
          </div>

          {/* Tunnel Bridge */}
          <div className="flex flex-col items-center justify-center rounded-2xl border border-dashed border-sky-500/40 bg-sky-500/5 p-3 text-center xl:col-span-3">
            <div className="flex items-center gap-2 text-xs font-semibold text-sky-300">
              <Network className="h-4 w-4" /> Outbound mTLS + yamux
            </div>
            <div className="mt-1 font-mono text-[11px] text-slate-400">TLS 1.3 • Ed25519 CA • :8443</div>
            <div className="mt-3 flex flex-wrap justify-center gap-1.5 font-mono text-[10px]">
              <span className="seaport-badge-ok tabular-nums">
                {sysQ.data ? `${sysQ.data.connected_agents} active tunnels` : `${onlineNodes} nodes online`}
              </span>
              <span className="rounded-full border border-slate-700 bg-slate-900 px-2 py-0.5 text-slate-300">
                0x00 Data / 0x01 PTY
              </span>
            </div>
          </div>

          {/* Zone 2 & 3 */}
          <div className="rounded-2xl border border-emerald-500/30 bg-slate-950/85 p-4 xl:col-span-4">
            <div className="flex items-center justify-between">
              <span className="seaport-badge-ok">Zone 2 &amp; 3 • Execution Plane</span>
              <span className="font-mono text-[11px] text-slate-400 tabular-nums">{onlineNodes}/{nodes.length} online</span>
            </div>
            <div className="mt-3 text-sm font-semibold text-slate-100">Runtime Workers, Docker/K3s &amp; BuildKit</div>
            <div className="mt-3 grid grid-cols-2 gap-2 text-[11px] text-slate-300">
              <div className="rounded-lg border border-slate-800 bg-slate-900/70 px-2.5 py-2">
                <div className="text-slate-400">File-First Root</div>
                <div className="mt-0.5 truncate font-mono font-semibold text-emerald-300">os.OpenRoot /opt/stacks</div>
              </div>
              <div className="rounded-lg border border-slate-800 bg-slate-900/70 px-2.5 py-2">
                <div className="text-slate-400">Managed Stacks</div>
                <div className="mt-0.5 font-mono font-semibold tabular-nums">{stacks.length} Stacks Synced</div>
              </div>
              <div className="rounded-lg border border-slate-800 bg-slate-900/70 px-2.5 py-2">
                <div className="text-slate-400">Ingress Edge</div>
                <div className="mt-0.5 font-mono font-semibold">Caddy Loopback / Traefik</div>
              </div>
              <div className="rounded-lg border border-slate-800 bg-slate-900/70 px-2.5 py-2">
                <div className="text-slate-400">Zone 3 Builders</div>
                <div className="mt-0.5 font-mono font-semibold">Railpack + Trivy/Grype</div>
              </div>
            </div>
          </div>
        </div>
      </section>

      {/* Interactive System Request Lifecycles */}
      <section className="seaport-card space-y-4 p-5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h3 className="flex items-center gap-2 text-sm font-semibold text-slate-100">
              <Activity className="h-4 w-4 text-cyan-400" />
              {isTH ? 'ลำดับการทำงานของเส้นทางวิกฤต (Request Lifecycles)' : 'Critical Data-Path & Request Lifecycles'}
            </h3>
            <p className="mt-0.5 text-xs text-slate-400">{flow.summary}</p>
          </div>
          <div className="flex flex-wrap gap-1.5 text-xs">
            {(Object.keys(FLOWS) as FlowKey[]).map((key) => (
              <button
                key={key}
                type="button"
                aria-pressed={activeFlow === key}
                onClick={() => setActiveFlow(key)}
                className={`rounded-xl border px-3 py-1.5 text-xs font-medium transition focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-cyan-400/60 ${
                  activeFlow === key
                    ? 'border-cyan-400/60 bg-cyan-500/15 text-cyan-200'
                    : 'border-slate-800 bg-slate-950/70 text-slate-400 hover:border-slate-700 hover:text-slate-200'
                }`}
              >
                {FLOWS[key].label}
              </button>
            ))}
          </div>
        </div>

        <div className="grid grid-cols-1 gap-3 md:grid-cols-2 lg:grid-cols-4">
          {flow.steps.map((st) => (
            <div key={st.step} className="rounded-xl border border-slate-800/90 bg-slate-950/80 p-3.5">
              <div className="flex items-center justify-between">
                <span className="font-mono text-xs font-bold text-cyan-400">STEP {st.step}</span>
                <span className="rounded-full border border-slate-700 bg-slate-900 px-2 py-0.5 font-mono text-[10px] text-slate-300">
                  {st.badge}
                </span>
              </div>
              <div className="mt-2 text-xs font-semibold text-slate-100">{st.title}</div>
              <p className="mt-1 text-[11px] leading-relaxed text-slate-400">{st.detail}</p>
            </div>
          ))}
        </div>
      </section>

      {/* 10 Core System Design Concepts Grid */}
      <section className="space-y-4">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div>
            <h3 className="flex items-center gap-2 text-base font-bold text-slate-100">
              <Database className="h-4 w-4 text-sky-400" />
              System Design Concepts Mapped to Compose Seaport
            </h3>
            <p className="text-xs text-slate-400">
              10 foundational distributed-systems pillars — inspect engineering tradeoffs and jump directly to each live operational console.
            </p>
          </div>
          <div className="flex flex-wrap gap-1.5 text-xs">
            {(
              [
                ['all', isTH ? 'ทั้งหมด (10)' : 'All (10)'],
                ['networking', isTH ? 'เครือข่ายและ Edge' : 'Networking & Edge'],
                ['storage', isTH ? 'สตอเรจและซิงค์' : 'Storage & Sync'],
                ['async', isTH ? 'คิวงานและการเฝ้าระวัง' : 'Async & Observability'],
                ['reliability', isTH ? 'เสถียรภาพและความปลอดภัย' : 'Reliability & Security'],
              ] as Array<[CategoryKey, string]>
            ).map(([k, label]) => (
              <button
                key={k}
                type="button"
                aria-pressed={category === k}
                onClick={() => setCategory(k)}
                className={`rounded-xl border px-3 py-1.5 text-xs font-medium transition focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-cyan-400/60 ${
                  category === k
                    ? 'border-cyan-400/60 bg-cyan-500/15 text-cyan-200'
                    : 'border-slate-800 bg-slate-900/60 text-slate-400 hover:border-slate-700 hover:text-slate-200'
                }`}
              >
                {label}
              </button>
            ))}
          </div>
        </div>

        <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
          {visiblePillars.map((p) => (
            <div key={p.id} className="seaport-card flex flex-col justify-between p-5">
              <div className="space-y-3">
                <div className="flex flex-wrap items-start justify-between gap-2">
                  <div className="flex items-center gap-2.5">
                    <div className="flex h-9 w-9 shrink-0 items-center justify-center rounded-xl border border-slate-800 bg-slate-950/80">
                      {p.icon}
                    </div>
                    <div>
                      <div className="text-sm font-semibold text-slate-100">{p.title}</div>
                      <div className="text-[11px] text-slate-400">{p.subtitle}</div>
                    </div>
                  </div>
                  <span className="seaport-badge-info tabular-nums">{p.liveMetric}</span>
                </div>

                <div className="grid grid-cols-1 gap-2.5 text-xs sm:grid-cols-2">
                  <div className="rounded-xl border border-slate-800/80 bg-slate-950/60 p-3">
                    <div className="mb-1 text-[10px] font-semibold uppercase tracking-wider text-amber-300">Engineering Tradeoff</div>
                    <p className="text-[11px] leading-relaxed text-slate-300">{p.tradeoff}</p>
                  </div>
                  <div className="rounded-xl border border-slate-800/80 bg-slate-950/60 p-3">
                    <div className="mb-1 text-[10px] font-semibold uppercase tracking-wider text-emerald-300">Platform Implementation</div>
                    <p className="text-[11px] leading-relaxed text-slate-300">{p.implementation}</p>
                  </div>
                </div>
              </div>

              <div className="mt-4 flex items-center justify-between border-t border-slate-800/80 pt-3 text-xs">
                <span className="flex items-center gap-1.5 font-mono text-[11px] uppercase text-slate-400">
                  <Server className="h-3 w-3" /> {p.category}
                </span>
                <button
                  type="button"
                  onClick={() => onNavigate(p.targetPage)}
                  className="inline-flex items-center gap-1.5 rounded-lg px-2 py-1 font-semibold text-cyan-300 hover:bg-cyan-500/10 hover:text-cyan-200 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-cyan-400/60"
                >
                  {p.targetLabel} <ArrowRight className="h-3.5 w-3.5" />
                </button>
              </div>
            </div>
          ))}
        </div>
      </section>
    </div>
  );
}
