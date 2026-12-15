# พิมพ์เขียวสถาปัตยกรรมและการพัฒนา (Implementation Blueprint): Compose Seaport v1.0
## แพลตฟอร์มบริหารจัดการ Docker Compose แบบ File-First Hybrid Control Plane + Outbound Multiplexed Agent

**รหัสเอกสาร:** DOC-09-IMPLEMENTATION-BLUEPRINT  
**เวอร์ชัน:** 1.0 (Production Baseline)  
**ชื่อระบบ / โมดูล Go:** `Compose Seaport` (`github.com/kingpac-dev/compose-seaport`)  
**สภาพแวดล้อมเป้าหมาย:** Linux Server / VPS (Production) + Windows (`windows/amd64` Dev/Test)

---

![Compose Seaport Hero Banner](assets/01-hero-banner.jpg)

## 1. การตัดสินใจทางสถาปัตยกรรมที่ล็อกสเปกแล้ว (Locked-In Decisions)

| หัวข้อ | ข้อกำหนดที่ล็อกสเปกสำหรับ Compose Seaport v1.0 |
| :--- | :--- |
| **ชื่อผลิตภัณฑ์ & แบรนด์** | **Compose Seaport** (UI, Docs, Labels) |
| **ชื่อไบนารี (5 ตัว)** | `seaport`, `seaport-agent`, `seaport-compose`, `seaport-builder`, `seaport-upgrader` |
| **Environment Prefix** | `SEAPORT_*` (`SEAPORT_MASTER_KEK`, `SEAPORT_DB_DRIVER`, `SEAPORT_DB_DSN`, `SEAPORT_STACKS_DIR`, `SEAPORT_HTTP_ADDR`, `SEAPORT_ADMIN_EMAIL`, `SEAPORT_ADMIN_PASSWORD`) |
| **ขอบเขตการส่งมอบ** | Full Platform v1.0 ครบ 21 โมดูล (รวม Unified Environment Management `/endpoints`) พร้อมชุดทดสอบอัตโนมัติทุก Gate |
| **ชุดติดตั้ง Production** | รองรับทั้ง 2 โหมด: `deploy/single-node/` (SQLite WAL + Caddy v2) และ `deploy/production-cluster/` (PostgreSQL 16 + Multi-Host Agent + Build Agent) พร้อม Multi-stage Dockerfiles และ Static Binaries (`linux/amd64`, `linux/arm64`) |
| **Tunnel Wire Protocol** | Pure Go **mTLS (Ed25519 Internal CA) + `hashicorp/yamux`** ใช้ Typed JSON-RPC 2.0 สำหรับ Control Streams และ Binary Frame (`0x00` Data, `0x01` PTY Resize) สำหรับ Streams — ไม่ต้องพึ่งพา `protoc` |
| **Web UI & Onboarding** | React 19 + TypeScript 5 + Vite 8 + Tailwind CSS 4 ฝังในไบนารี (`//go:embed all:dist`), รองรับ 2 ภาษา **EN / TH** (เริ่มต้น EN), First-Run Web Setup Wizard + Env Bootstrap |
| **การเชื่อมต่อ Portainer.io** | รองรับ Co-existence API Proxy + Two-Way Environment Sync (`/endpoints`, Groups, Tags, Docker/Kubernetes Proxy) + Migration Readiness Dry-Run Audit + Guided File-First Takeover โดยไม่หยุดคอนเทนเนอร์เดิม |

---

## 2. รายการเวอร์ชันซอฟต์แวร์และไลบรารีที่ยืนยันแล้ว (Verified Bill of Materials)

### 2.1 Go Modules (`go 1.26`, `CGO_ENABLED=0`)
- **Root `go.mod`:**
  - `github.com/moby/moby/client v0.6.4` + `github.com/moby/moby/api v1.57.1` (Automatic API Version Negotiation สำหรับ Docker Engine v29+)
  - `modernc.org/sqlite v1.64.0` (Pure Go SQLite + WAL Mode)
  - `github.com/jackc/pgx/v5 v5.13.0` + `github.com/riverqueue/river v0.40.0` + `github.com/riverqueue/river/riverdriver/riverpgxv5 v0.40.0`
  - `github.com/hashicorp/yamux v0.1.2`
  - `github.com/casbin/casbin/v2 v2.135.0`
  - `github.com/coreos/go-oidc/v3 v3.22.0`
  - `github.com/coder/websocket v1.8.16`
  - `github.com/BurntSushi/toml v1.6.0`
  - `github.com/google/uuid v1.6.0`
  - `golang.org/x/crypto v0.61.0` (Argon2id)
  - `gopkg.in/yaml.v3 v3.0.1`
- **Isolated `cmd/seaport-compose/go.mod`:**
  - `github.com/compose-spec/compose-go/v2 v2.15.0` + `gopkg.in/yaml.v3 v3.0.1` (แยกโมดูลใน `go.work` เพื่อป้องกัน Dependency Conflict และป้องกัน `os.Exit(1)` ของ Cobra ไม่ให้กระทบ Agent หลัก)

### 2.2 Frontend (`web/package.json`)
- `react`, `react-dom`, `vite`, `@vitejs/plugin-react`, `tailwindcss`, `@tailwindcss/vite`, `typescript`
- `monaco-editor`, `monaco-yaml` (ผูก JSON Schema `compose-spec.json` และ Vite `?worker`)
- `@xterm/xterm`, `@xterm/addon-fit`, `@xterm/addon-web-links`
- `@xyflow/react`, `elkjs`
- `@tanstack/react-query`, `@tanstack/react-virtual`, `lucide-react`

---

## 3. โครงสร้าง Monorepo (`go.work`) และแผนผัง 20 โมดูล

```text
Compose-Seaport/
├── go.work                           # เชื่อม . และ ./cmd/seaport-compose
├── go.mod                            # github.com/kingpac-dev/compose-seaport
├── Makefile & scripts/               # build scripts + install-agent.sh
├── cmd/
│   ├── seaport/                      # Control Plane + Embedded Web UI (web.DistFS)
│   ├── seaport-agent/                # Outbound Host Agent (mTLS + yamux)
│   ├── seaport-builder/              # Dedicated Build Agent (Railpack / BuildKit / Scanner)
│   ├── seaport-upgrader/             # Zero-Interrupt Self-Upgrader (flock / cross-OS lock)
│   └── seaport-compose/              # Isolated Compose Runner (แยก go.mod, JSON-RPC stdin/stdout)
├── pkg/
│   ├── security/                     # เกราะ 4 ชั้น: os.OpenRoot, Regex Allowlist, Mount Denylist, SSRF Guard, Redactor
│   ├── rpc/                          # Pure-Go Typed JSON-RPC 2.0 + Binary Stream Framing
│   └── types/                        # Domain & Wire DTOs
├── internal/
│   ├── controlplane/
│   │   ├── config/                   # SEAPORT_* config + Env Bootstrap
│   │   ├── db/                       # Dual-DB Store (SQLite WAL + PostgreSQL 16+) + 001_init.sql & 002_endpoints.sql
│   │   ├── auth/                     # [01] Argon2id, JWT, OIDC/SSO, Casbin Domain RBAC, IDOR Guard, Setup Wizard
│   │   ├── org/                      # [02] Org -> Project -> Environment + Quotas
│   │   ├── vault/                    # [03] Envelope Encryption (KEK/DEK AES-256-GCM) + Log Masker
│   │   ├── queue/                    # [04] Dual-Mode Transactional JobQueue (Postgres river + SQLite WAL Lease)
│   │   ├── tunnel/                   # [05] Ed25519 Internal CA + Outbound mTLS/yamux Hub + Join Tokens
│   │   ├── gitops/                   # [06] GitHub/GitLab/Bitbucket HMAC-SHA256 Webhooks + Watch Paths + PR Previews
│   │   ├── templates/                # [07] Dual-Format Parser (Dokploy template.toml + Portainer v3 JSON)
│   │   ├── audit/                    # [08] Immutable Audit Logs (YAML Diff) + Slack/Discord/Telegram/Webhook
│   │   ├── bridge/                   # [18] Portainer.io Two-Way Proxy (Endpoints, Groups, Tags, Docker/K8s) + Dry-Run Audit + Takeover
│   │   ├── endpoints/                # [21] Unified /endpoints Service (Groups, Tags, Wizard, Manage Access RBAC, 4-Backend Router)
│   │   ├── swarm/                    # Optional Swarm Inspector + live-restore:true Conflict Detector
│   │   └── api/                      # REST (handlers_core/ops/endpoints) + SSE + WebSocket PTY + SPA Embedded Server
│   ├── agent/
│   │   ├── engine/                   # [09] Moby v29 Client (Auto Negotiation) + Container/Image/Volume+Archive/Network
│   │   ├── composeclient/            # [10] ComposeDeployer Subprocess Client
│   │   ├── securefs/                 # [11] File-First /opt/stacks/<project>/<stack>/ ผ่าน os.OpenRoot
│   │   ├── streammux/                # [12] stdcopy 8-Byte Demux + SSE Last-Event-ID + PTY WebSocket Resize
│   │   ├── proxy/                    # [13] Pluggable ProxyDriver (Caddy v2 Admin API 127.0.0.1:2019 & Traefik v3)
│   │   ├── rollout/                  # [14] 4-Step Non-Swarm Zero-Downtime Rolling Update + Pre-Flight + Auto-Rollback
│   │   ├── hostops/                  # [15] Cgroups v2 Telemetry (Shmem>25%, CFS>5%), Log Audit, Logical Dump + Restic
│   │   └── client/                   # Outbound mTLS+yamux Dialer (Backoff+Full Jitter) + Local In-Process Adapter
│   └── builder/
│       ├── pipeline/                 # [16] Railpack / Dockerfile / Compose Build + BuildKit GC (≥10GB) + Registry Push
│       └── scanner/                  # [17] Trivy / Grype CVE Scanner + Compose Security Linter
├── web/                              # [19, 20] React 19 + TS + Tailwind 4 + EN/TH i18n (รวม EndpointsPage.tsx & //go:embed all:dist)
├── deploy/
│   ├── Dockerfile.seaport / Dockerfile.agent / Dockerfile.builder
│   ├── single-node/                  # SQLite WAL + Caddy v2 All-in-One
│   └── production-cluster/           # PostgreSQL 16 + Control Plane + Runtime Node + Build Node
└── tests/
    ├── security/                     # Red-Team Suite: CWE-22, CWE-78, AST Zero sh -c, CWE-639 IDOR, SSRF, Secret Leak
    └── integration/                  # Dual-DB, mTLS+yamux Tunnel, 10 req/s Rollout Load Test, Portainer Mock
```

---

## 4. กฎเหล็กความปลอดภัยและเสถียรภาพ (Non-Negotiable Guardrails)

![4-Layer Defense-in-Depth & Envelope Vault](assets/05-security-defense-in-depth.jpg)
![File-First Single Source of Truth](assets/03-file-first-workflow.jpg)

1. **Zero `sh -c` / `bash -c` / `cmd /c`:** ทุกการเรียกโปรเซสภายนอกต้องใช้ `exec.CommandContext(ctx, bin, args...)` ตรวจสอบอัตโนมัติด้วย Go AST Test (`tests/security/no_shell_test.go`)
2. **เกราะป้องกัน 4 ชั้น (`pkg/security`):**
   - `os.OpenRoot(stackDir)` ทุกการอ่าน/เขียน/ลบไฟล์ Stack ป้องกัน Path Traversal และ Symlink Escape
   - Regex Allowlist `^[a-z0-9][a-z0-9_-]{0,62}$` บนชื่อ `project`, `stack`, `service` ในทุก Endpoint (Read/Write/Delete)
   - File Allowlist: `{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml", ".env"}`
   - Bind Mount Denylist: `/`, `/etc`, `/proc`, `/sys`, `/dev`, `/boot`, `/root`, `/var/run/docker.sock` (ยกเว้น `PlatformSuperAdmin`)
   - SSRF Guard: บล็อก Loopback / Link-Local (`169.254.169.254`) / RFC1918 บน Webhook URL และ Custom DNS Endpoints
3. **Never Delete User Bind Mounts Automatically:** การลบ Stack จะลบเฉพาะ Container/Network ของ Compose ห้ามลบโฟลเดอร์ข้อมูล Bind Mount บนดิสก์เว้นแต่ผู้ใช้อนุมัติแบบเจาะจง
4. **Caddy Loopback Isolation:** บังคับผูก Caddy Admin API ที่ `127.0.0.1:2019` เท่านั้น และไม่เปิด Docker Socket ให้ Caddy
5. **Cross-OS Portability:** รองรับทั้ง Linux Production (`/opt/stacks`, `/sys/fs/cgroup`, `flock`) และ Windows Dev/Test ผ่าน Build Tags และ Injectable Paths

---

## 5. แผนการดำเนินงาน 4 Milestones และเกณฑ์ผ่าน (Exit Gates)

- **Milestone 1 (Core File-First Engine & Embedded IDE):** `go.work`, `pkg/security`, `pkg/rpc`, Dual-DB Schema, Argon2id Auth + Setup Wizard, `seaport-compose`, `securefs`, `engine` (Moby v29 + CLI Stack Adoption + Volume File Browser), `streammux` (SSE + PTY), Embedded React 19 UI (EN/TH, Monaco YAML, Virtualized Logs, xterm.js) -> **Gate 1:** Red-Team CWE-22/CWE-78/AST Tests + Frontend Build + `seaport` Build
- **Milestone 2 (PaaS Layer, Queue, Vault, GitOps, Proxy, Build):** `org`, `vault` (KEK/DEK + Log Masker), Dual-Mode `queue` (`river` + SQLite `BEGIN IMMEDIATE` Lease Recovery), `gitops` (HMAC + Watch Paths + PR Previews), `proxy` (Caddy v2 + Traefik v3 + ACME DNS-01), `seaport-builder` (Railpack/Dockerfile + BuildKit GC >= 10GB) -> **Gate 2:** Queue Crash Recovery, Vault Isolation, Proxy Config, GitOps Webhook Tests
- **Milestone 3 (Multi-Host Agent, Zero-Downtime Rollout, Backups, Telemetry):** Ed25519 CA & `tunnel` Hub, Outbound `seaport-agent` (Full Jitter Backoff), 4-Step `rollout` Controller + Pre-Flight Check + Auto-Rollback, `hostops` (Cgroups v2 Shmem/CFS + Log Audit + Logical DB Dump + Restic/Rclone) -> **Gate 3:** Real mTLS+yamux Tunnel Test, `10 req/s` Zero-Downtime Load Test (`0 Failed Requests`), Auto-Rollback Test
- **Milestone 4 (Enterprise, Portainer Bridge, Topology, Templates & Bundles):** Casbin Domain RBAC + CWE-639 IDOR Guard + OIDC, Immutable Audit Logs (YAML Diff) + Notifications, `bridge` (3-Step Portainer.io Co-existence -> Dry-Run -> Guided File-First Takeover), `endpoints` (`/endpoints` Environment Management, Groups, Tags, 2-Step Quick Setup Wizard, Two-Way Portainer Sync), `templates` (Dokploy TOML + Portainer v3 JSON), `scanner`, `seaport-upgrader`, `swarm`, `@xyflow/react + elkjs` Topology UI, `deploy/` Production Bundles, `README.md` -> **Gate 4:** Full `go test -race ./...`, Full Red-Team Pentest Suite, Cross-Compile 5 Binaries (`linux/amd64`, `linux/arm64`, `windows/amd64`), Live Smoke Test (Setup Wizard + Embedded UI + Idle RAM < 95 MB)

---

## 6. สถาปัตยกรรมระบบบริหารจัดการ Environments (`/endpoints`) และการผสาน Portainer.io แบบ 2 ทาง

![Unified Environment Management (/endpoints)](assets/08-endpoints-environment-management.jpg)
![2-Step Environment Quick Setup Wizard & Per-Endpoint RBAC](assets/09-environment-quick-setup-wizard.jpg)

- **การแยก Domain ชัดเจน:** ตาราง `environments` (`001_init.sql`) ใช้แทน Stage ของแอปพลิเคชัน (`Org -> Project -> Environment` เช่น `dev`, `staging`, `production`) ส่วน `002_endpoints.sql` เพิ่ม `endpoints`, `endpoint_groups`, `endpoint_tags` และ `endpoint_access` สำหรับโครงสร้างพื้นฐาน (`/endpoints`) โดยเฉพาะ จึงไม่ชนกันทั้งใน SQLite WAL และ PostgreSQL 16+
- **Unified Endpoint Router (4 Backends):** เมนู **Active Environment** และ `/api/v1/endpoints/{id}/...` รวมถึง `/api/v1/resources/...?endpoint_id=` กระจายคำสั่งไปยังปลายทาง 4 รูปแบบอัตโนมัติ:
  1. `socket` — Docker Engine ผ่าน Local Unix Socket / Windows Named Pipe
  2. `seaport_agent` / `edge_agent` — Outbound `mTLS 1.3 + yamux` Tunnel Hub (`Hub.CallRPC`)
  3. `docker_api` — Direct Moby Engine v29 Client (`NewMobyEngineWithConfig`) พร้อมถอดรหัส TLS CA/Cert/Key จาก Envelope Vault
  4. `portainer_synced` — Two-Way Portainer Proxy (`bridge.Service`) รองรับทั้ง Docker Proxy (`/api/endpoints/{id}/docker/...`), Kubernetes Namespaces Proxy (`/kubernetes/api/v1/namespaces`) และการซิงค์สร้าง/แก้ไข/ลบ Endpoint (`POST/PUT/DELETE /api/endpoints`)
- **2-Step Quick Setup Wizard & CWE-639 Manage Access Guard:** สร้างคำสั่งติดตั้ง Copy-Ready แยก OS (`Linux & Windows WSL` / `Windows WCS`) และออก One-Time Join Token อัตโนมัติ พร้อมตรวจสอบสิทธิ์ราย Endpoint ใน `AuthorizeEndpoint` (`endpoint_admin`, `operator`, `helpdesk`, `read_only`)
