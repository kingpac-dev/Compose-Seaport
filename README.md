![Compose Seaport Hero Banner](docs/assets/01-hero-banner.jpg)

# Compose Seaport v2.1

<p align="center">
  <img src="docs/assets/logo.png" alt="Compose Seaport Logo" width="88" />
</p>

**Compose Seaport** is a lightweight, production-hardened **File-First Docker Compose, K3s/Kubernetes & Self-Hosted PaaS Control Plane** written in Go (`1.26+`, single static binary with embedded React 19 Web IDE). It combines low-level Docker Engine v29 & K3s/K8s infrastructure control (including K8s Services & Multi-Doc YAML Apply) with private OCI registries, persistent Custom App Blueprints, GitOps, Railpack/BuildKit builds, geo-failover Reverse Proxy + Auto-TLS, zero-downtime rolling updates, node maintenance/cordon lifecycle, Envelope Vault DEK rotation, encrypted Stack revision history & Revision Diff-vs-Current comparison, Cross-Environment Stack Promotion/Clone & Round-Trip Portable JSON Export/Import Bundles, Bulk Fleet Stack Operations, Fleet-Wide File-First Host Disk Drift Detection & Sync, Organization Resource Quotas & Safe Project/Environment Lifecycle governance, an 8-point Enterprise Security & Compliance Posture Scorecard (`A–F`), sanitized Full-Org Control-Plane JSON Snapshots, granular RBAC Binding revocation & Alert Channel pause/resume, Control Plane System Footprint diagnostics, scoped Personal Access Tokens (`spt_pat_`), OWASP security headers & login rate limiting, AI diagnostics with Vault redaction, 30-day FinOps right-sizing + Prometheus metrics, DR restore runbooks, OpenTofu/Terraform HCL export, global `Ctrl+K` Command Palette, and seamless **Portainer.io Bridge & Guided Migration**.

---

## Key Architecture & Capabilities

![Compose Seaport Web IDE Preview](docs/assets/07-web-ide-dashboard-preview.jpg)

### 3-Zone Hybrid Topology & File-First Workflow

![3-Zone Hybrid Control Plane Topology](docs/assets/02-3zone-architecture.jpg)
![File-First Single Source of Truth](docs/assets/03-file-first-workflow.jpg)

- **File-First Source of Truth (`/opt/stacks/<project>/<stack>/`):** Edit via the embedded Monaco YAML IDE, GitOps webhooks, or directly on the host CLI without *Limited Control* lock-in. Discover & adopt existing CLI stacks via `com.docker.compose.project`.
- **Dual-Mode Storage & Transactional Queue (Zero Redis):** Runs immediately on **SQLite WAL** (`BEGIN IMMEDIATE` lease queue with crash recovery) for single-node setups or **PostgreSQL 16+ with `river`** (`SKIP LOCKED` + `LISTEN/NOTIFY`) for multi-host clusters.
- **3-Zone Outbound mTLS + `yamux` Tunnel:** Managed Runtime Nodes (Zone 2) and Dedicated Build Servers (Zone 3) dial **outbound** over TLS 1.3 + Ed25519 Internal CA + `hashicorp/yamux` — zero inbound ports needed on worker hosts behind NAT/firewalls.
- **4-Layer Defense-in-Depth (`pkg/security`):**
  1. `os.OpenRoot(stackDir)` kernel-confined stack file I/O
  2. Strict regex allowlist (`^[a-z0-9][a-z0-9_-]{0,62}$`) & file allowlist (`compose.yaml`, `compose.yml`, `docker-compose.yaml`, `docker-compose.yml`, `.env`)
  3. **Zero `sh -c` execution** (enforced by Go AST security test)
  4. System bind-mount denylist + SSRF URL guard + AES-256-GCM Envelope Encryption (`KEK -> Tenant DEK -> Secret`) + Log Secret Redactor
- **Pluggable Proxy & Zero-Downtime Rollout:** Caddy v2 (strictly loopback `127.0.0.1:2019/load`, zero Docker socket) & Traefik v3 (`wollomatic/socket-proxy`), plus a 4-step rollout (Parallel Start -> Healthcheck Gate -> Atomic Cutover -> Drain & Cleanup with Auto-Rollback) for the service behind a stack's proxy route. A stack without a proxy route cannot be rolled out without downtime; the Rollout action then stops before changing anything.
- **Pull request previews (opt-in):** each same-repository pull request runs as its own stack `<stack>-pr-<n>` with its own volumes, networks and random host ports, never receives Vault secrets, and is removed when the pull request closes.
- **Restorable backups:** Restic snapshots hold the stack folder together with logical dumps of PostgreSQL, MariaDB/MySQL or MongoDB; S3 keys and the repository password are stored sealed per policy, and a run only counts as completed when Restic reported a snapshot.

![4-Step Non-Swarm Zero-Downtime Rolling Update](docs/assets/04-zero-downtime-rollout.jpg)

![4-Layer Defense-in-Depth & Envelope Vault](docs/assets/05-security-defense-in-depth.jpg)
- **Portainer.io Bridge & Guided Takeover:** Connect existing Portainer servers via `X-API-Key`, manage endpoints/containers in Co-existence mode, run a Dry-Run Migration Readiness Audit, and adopt stacks into `/opt/stacks` **without stopping running containers**.
- **Unified Environment Management (`/endpoints`):** Portainer-parity Environment management with **Groups** (`Production`, `UAT`, `DevOps`, `Unassigned`), **Tags**, per-endpoint **Manage access** RBAC policies, a 2-step **Environment Quick Setup Wizard** (Docker Standalone/Swarm, Podman, Kubernetes, ACI, Seaport Outbound mTLS Agent, Portainer Agent `:9001`, API, Socket), and two-way sync of **Portainer.io Environments** (`GET/POST/PUT/DELETE /api/endpoints` + Docker/Kubernetes proxy).
- **Bilingual Embedded Web UI:** React 19 + TypeScript + Tailwind 4 + `monaco-yaml` + `@xterm/xterm` (binary resize `0x01`) + Virtualized SSE Logs (`Last-Event-ID`, pure text nodes) + `@xyflow/react` & `elkjs` Topology Graph, supporting **English / Thai (EN/TH)**.

---

## Quick Start (Linux Production)

> **Complete Manuals (TH):** [11 Installation & User Manual v2.1](docs/11_installation_and_user_manual_v2_1.md) • [10 Ubuntu 26.04 LTS Guide](docs/10_ubuntu_26_04_installation_and_user_guide.md) • One-command setup: `sudo bash scripts/install-ubuntu-26.04.sh --configure-ufw`

![Compose Seaport v2.1 Deployment Topologies & Install Matrix](docs/assets/19-deployment-topologies-and-install-matrix.jpg)

### Option A: Single-Node All-in-One (SQLite WAL + Caddy v2)

```bash
cd deploy/single-node
cp .env.example .env
# Edit .env and set a 32-byte hex SEAPORT_MASTER_KEK (`openssl rand -hex 32`)
docker compose up -d --build
```

Open `http://<server-ip>:8080` to complete the **First-Run Web Setup Wizard** (or pass `SEAPORT_ADMIN_EMAIL` & `SEAPORT_ADMIN_PASSWORD` for headless bootstrap).

### Option B: Multi-Host Production Cluster (PostgreSQL 16 + Outbound Agents)

1. **Zone 1 (Control Plane):**
   ```bash
   cd deploy/production-cluster
   cp .env.example .env
   docker compose -f compose.control-plane.yaml up -d --build
   ```
2. **Zone 2 (Managed Runtime Node behind NAT/Firewall):**
   Mint a one-time Join Token in **Nodes & Backups -> Add Outbound Node**, then run on the target Linux host:
   ```bash
   SEAPORT_CONTROL_URL=https://seaport.example.com \
   SEAPORT_TUNNEL_ADDR=seaport.example.com:8443 \
   SEAPORT_JOIN_TOKEN=spt_... \
   ./scripts/install-agent.sh
   docker compose --env-file /var/lib/seaport-agent/agent.env -f deploy/production-cluster/compose.runtime-node.yaml up -d
   ```
3. **Zone 3 (Dedicated Build Server):**
   ```bash
   docker compose -f deploy/production-cluster/compose.build-node.yaml up -d --build
   ```

---

## Unified Environment Management (`/endpoints`) & Two-Way Portainer.io Sync

![Unified Environment Management (/endpoints)](docs/assets/08-endpoints-environment-management.jpg)
![2-Step Environment Quick Setup Wizard & Per-Endpoint RBAC](docs/assets/09-environment-quick-setup-wizard.jpg)

- **Portainer-Parity `/endpoints` Console:** Search, filter by source (`Compose Seaport` / `Portainer.io`) or **Group** (`Production`, `UAT`, `DevOps`, `Unassigned`), sort columns, live `Ping` snapshot inspection, bulk `Remove` (with optional remote Portainer deletion), and **Tags** management.
- **2-Step Quick Setup Wizard:** Connect **Docker Standalone**, **Docker Swarm**, **Podman**, **Kubernetes**, **ACI**, or **Portainer.io Sync** via **Outbound Seaport Agent (`mTLS + yamux`)**, **Portainer Agent (`:9001`)**, **Direct TLS API (`:2376`, certs encrypted in Envelope Vault)**, or **Local Socket** with copy-ready commands for `Linux & Windows WSL` and `Windows WCS`.
- **Per-Endpoint `Manage access` (CWE-639 Guard):** Assign granular roles (`endpoint_admin`, `operator`, `helpdesk`, `read_only`) per environment.
- **Active Environment Switcher & Two-Way Portainer Operations:** Switch your active sidebar Environment to manage containers, images, volumes, networks, logs, or Kubernetes namespaces directly across native hosts or Portainer-backed endpoints, and push name/group/tag edits back to Portainer.io (`PUT /api/endpoints/{id}`).

---

## v2.1 Full-Stack Performance & Ergonomic UI Showcase

![Compose Seaport v2.1 Full-Stack Performance Architecture](docs/assets/16-v21-performance-architecture.jpg)
![Stacks Web IDE v2.1 & Sticky Container Inspector](docs/assets/17-stacks-ide-and-container-inspector.jpg)
![Keyboard-First UX & 5-Tab Governance Console](docs/assets/18-keyboard-first-ux-and-governance-console.jpg)

- **Backend Performance:** 12 secondary SQLite/PG indexes (`008_v21_performance_indexes.sql`), SQLite WAL memory cache tuning, UUIDv7 deterministic FIFO claiming, HTTP gzip compression (streaming-safe WS/SSE bypass), immutable asset cache headers, O(1) `userOrgs` RBAC cache, and bounded 6-worker `POST /api/v1/endpoints/ping-all` & fleet drift scanning.
- **Frontend Bundle & Keyboard-First UX:** Route-level `React.lazy` + hover prefetch + split `@xyflow`/`@xterm` CSS (`323.65 kB` initial JS / `99.13 kB` gzip, `71.01 kB` CSS), non-thrashing Monaco IDE with `Ctrl+S`, zero `window.confirm()` (`ConfirmDialog` + `ToastProvider`), shimmer skeletons, `250ms` debounced filtering, and global shortcuts (`Ctrl+K`, `/`, `?`, `G + <key>`, `Esc`).

---

## v2.2 Create Stack: 4 Build Methods

- **Web editor, Upload, Git repository, Custom template** in one form, with environment variables (simple / advanced / load `.env`), access control, and optional immediate deploy.
- **Git repository:** Vault-sealed credentials and webhook secrets, branch/tag reference, compose path, additional paths merged by Docker Compose rules, and redeploy on webhook push or manual Sync. `.env` values edited in Seaport survive a sync.
- **Access control:** stacks set to *Administrators* are visible and manageable only by `superadmin` and `org_admin`.

---

## v2.0 Enterprise Architecture & Visual Showcase

### Interactive System Design Console (`/architecture`) & Keyboard-First Auth UX

![System Design & Live Architecture Console (/architecture)](docs/assets/10-system-design-architecture-console.jpg)
![Split-Screen Auth UX & Ctrl+K Command Palette](docs/assets/15-split-screen-auth-and-command-palette.jpg)

### File-First Drift Detection, Portable Bundles & Security Posture Scorecard

![File-First Disk Drift Detection & Portable Stack Bundles](docs/assets/12-file-first-drift-and-portable-bundles.jpg)
![Security Posture Scorecard & Envelope Vault Key Hierarchy](docs/assets/11-security-posture-and-envelope-vault.jpg)

### Fleet Bulk Ops, Quotas, 30-Day FinOps & GitOps-to-K3s CI/CD

![Fleet Bulk Operations, FIFO Queue, Quotas & FinOps](docs/assets/13-fleet-bulk-ops-and-quotas-finops.jpg)
![GitOps Webhooks, Zone 3 Build Agent & K3s Multi-Doc Apply](docs/assets/14-kubernetes-and-gitops-cicd-pipeline.jpg)

---

## Migrating from Portainer.io

![Portainer.io Bridge & Zero-Downtime Migration](docs/assets/06-portainer-migration-bridge.jpg)

1. Open **Portainer Bridge** in the Compose Seaport UI.
2. Enter your existing Portainer URL and Access Token (`X-API-Key`).
3. Browse endpoints/containers immediately in **Co-existence Mode**, run **Dry-Run Audit** on any stack to inspect relative mounts/external networks, and click **Guided File-First Takeover** to write `compose.yaml` + `.env` to `/opt/stacks` without container downtime.

---

## Building & Testing from Source

```powershell
# Build Web UI + cross-compile all 5 static binaries (linux/amd64, linux/arm64, windows/amd64)
.\scripts\build.ps1

# Run full Go test suite with race detector & Red-Team security tests
go test -race ./...
cd cmd\seaport-compose; go test -race ./...
```

---

## Documentation Index
- [01 Research Report](docs/1_research_report.md)
- [02 Project Master Plan](docs/2_project_master_plan.md)
- [03 System Blueprint](docs/3_system_blueprint.md)
- [04 Technical Design & Specs](docs/4_technical_design_technical_specifications.md)
- [05 Modules & Future Enhancements](docs/5_future_enhancements.md)
- [06 Tech Stack Recommendation](docs/6_tech_stack_recommendation.md)
- [07 AI Prompt Templates](docs/7_prompt_template_for_ai_system_design_generation.md)
- [08 AI Agents Team Structure](docs/8_ai_agents.md)
- [09 Implementation Blueprint (v1.0)](docs/9_implementation_blueprint.md)
- [10 Ubuntu 26.04 LTS Installation, Configuration & User Guide (TH)](docs/10_ubuntu_26_04_installation_and_user_guide.md)
- [11 Complete Installation & User Manual v2.1 (TH)](docs/11_installation_and_user_manual_v2_1.md)
