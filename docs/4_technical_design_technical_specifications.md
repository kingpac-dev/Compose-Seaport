# เอกสารการออกแบบทางเทคนิค (Technical Design) และข้อกำหนดทางเทคนิค (Technical Specifications)
## แพลตฟอร์มจัดการ Docker Compose แบบ Web UI (ComposeControl)

**รหัสเอกสาร:** DOC-04-TECH-DESIGN-SPECS  
**เวอร์ชัน:** 1.0  
**ภาษาและรันไทม์เป้าหมาย:** Go 1.24.3+, React 19 + TypeScript 5.x, PostgreSQL 16+ / SQLite 3.45+ (WAL Mode)

---

## 1. โครงสร้างซอร์สโค้ดและ Workspace (`go.work`)

เพื่อแก้ไขปัญหา Dependency Conflict ระหว่าง `github.com/moby/moby/client` (Docker Engine v29) กับ `github.com/docker/compose/v5` (ซึ่งยังอ้างอิง `docker/cli v28.5.2+incompatible`) รวมถึงป้องกันการเรียก `os.Exit(1)` จากไลบรารี Cobra ระบบจึงแบ่งโครงสร้างออกเป็น Multi-Module Workspace และแยก `compose-runner` เป็น Helper Subprocess Binary:

```text
composecontrol/
├── go.work                          # Go Multi-Module Workspace Definition
├── cmd/
│   ├── control-plane/               # Binary 1: ศูนย์กลางควบคุม + Embedded Web UI
│   ├── host-agent/                  # Binary 2: Outbound Agent สำหรับโหนดรันงาน
│   ├── build-agent/                 # Binary 3: Build Agent สำหรับ Railpack/BuildKit
│   └── compose-runner/              # Binary 4: Isolated Subprocess สำหรับ Compose v5 SDK
├── pkg/
│   ├── proto/                       # gRPC & JSON-RPC Wire Definitions
│   └── security/                    # os.OpenRoot Wrappers, Regex Allowlists, Crypto
├── internal/
│   ├── controlplane/
│   │   ├── api/                     # HTTP/2 REST & SSE Handlers
│   │   ├── auth/                    # OIDC, JWT, Casbin Domain RBAC
│   │   ├── db/                      # Dual-DB Store (PostgreSQL & SQLite WAL)
│   │   ├── queue/                   # JobQueue Interface (river & SQLite Lease Adapter)
│   │   ├── tunnel/                  # mTLS + yamux Hub & Ed25519 CA
│   │   ├── vault/                   # Envelope Encryption (KEK/DEK AES-256-GCM)
│   │   └── bridge/                  # Portainer.io API Bridge & Migration Engine
│   └── agent/
│       ├── engine/                  # Moby v29 Client Wrapper (Auto API Negotiation)
│       ├── proxy/                   # Pluggable Proxy Drivers (Traefik v3 & Caddy v2)
│       ├── rollout/                 # Zero-Downtime Rolling Update State Machine
│       ├── telemetry/               # Direct Cgroups v2 Reader & Disk Diagnostics
│       └── backup/                  # Logical DB Dump & Restic/Rclone Runner
└── web/                             # React + TypeScript + Vite SPA (Embedded via //go:embed)
```

---

## 2. การออกแบบฐานข้อมูลและระบบคิวงาน (Database & Queue Specifications)

### 2.1 โครงสร้างตารางหลัก (Cross-DB Compatible Schema)
ตารางทั้งหมดออกแบบให้รองรับทั้ง **PostgreSQL 16+** และ **SQLite 3.45+ (WAL Mode)** โดยใช้ชนิดข้อมูลมาตรฐาน (`TEXT` สำหรับ UUIDv7, `INTEGER` สำหรับ Timestamp Unix Milliseconds และ `TEXT` สำหรับ JSON Payload):

```sql
-- ตารางโครงสร้างองค์กรและสภาพแวดล้อม
CREATE TABLE organizations (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    slug TEXT NOT NULL UNIQUE,
    created_at INTEGER NOT NULL
);

CREATE TABLE projects (
    id TEXT PRIMARY KEY,
    org_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    slug TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    UNIQUE(org_id, slug)
);

CREATE TABLE environments (
    id TEXT PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    slug TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    UNIQUE(project_id, slug)
);

-- ตารางโหนดเซิร์ฟเวอร์ที่เชื่อมต่อผ่าน Outbound mTLS
CREATE TABLE nodes (
    id TEXT PRIMARY KEY,
    org_id TEXT NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    role TEXT NOT NULL CHECK (role IN ('runtime', 'build', 'hybrid', 'portainer_bridge')),
    status TEXT NOT NULL CHECK (status IN ('pending', 'online', 'offline', 'degraded')),
    cert_fingerprint TEXT UNIQUE,
    metadata_json TEXT NOT NULL DEFAULT '{}',
    last_seen_at INTEGER
);

-- ตาราง Stacks (File-First Reference)
CREATE TABLE stacks (
    id TEXT PRIMARY KEY,
    env_id TEXT NOT NULL REFERENCES environments(id) ON DELETE CASCADE,
    node_id TEXT NOT NULL REFERENCES nodes(id),
    name TEXT NOT NULL,
    disk_path TEXT NOT NULL,
    git_repo_url TEXT,
    git_branch TEXT,
    watch_paths_json TEXT NOT NULL DEFAULT '[]',
    proxy_driver TEXT NOT NULL DEFAULT 'caddy',
    rollout_strategy TEXT NOT NULL DEFAULT 'zero_downtime',
    status TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    UNIQUE(node_id, name)
);

-- ตารางความลับเข้ารหัสแบบ Envelope Encryption
CREATE TABLE secrets (
    id TEXT PRIMARY KEY,
    scope_type TEXT NOT NULL CHECK (scope_type IN ('org', 'project', 'env', 'stack')),
    scope_id TEXT NOT NULL,
    key_name TEXT NOT NULL,
    encrypted_dek BLOB NOT NULL,
    nonce BLOB NOT NULL,
    ciphertext BLOB NOT NULL,
    key_version INTEGER NOT NULL DEFAULT 1,
    updated_at INTEGER NOT NULL,
    UNIQUE(scope_type, scope_id, key_name)
);

-- ตารางคิวงานสำหรับโหมด SQLite WAL (โหมด PostgreSQL ใช้ตารางของไลบรารี river)
CREATE TABLE job_queue_leases (
    id TEXT PRIMARY KEY,
    server_partition TEXT NOT NULL,
    service_fifo_key TEXT NOT NULL,
    job_type TEXT NOT NULL,
    payload_json TEXT NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('queued', 'running', 'completed', 'failed', 'cancelled')),
    worker_id TEXT,
    lease_expires_at INTEGER,
    attempt INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 3,
    created_at INTEGER NOT NULL
);
CREATE INDEX idx_job_queue_poll ON job_queue_leases(server_partition, state, created_at);
```

### 2.2 ข้อกำหนดการทำงานของ Dual-Mode Job Queue
* **PostgreSQL Mode:** ใช้ไลบรารี `river` อาศัย `SELECT ... FOR UPDATE SKIP LOCKED` ร่วมกับ `LISTEN/NOTIFY` เพื่อความหน่วงระดับมิลลิวินาที
* **SQLite WAL Mode:** ใช้ Polling Worker ทุก $250\text{ ms}$ ควบคู่ In-Process Go Channel Notification โดยดึงงานภายใต้ธุรกรรม `BEGIN IMMEDIATE` และตรวจสอบเงื่อนไข **Per-Service FIFO** (ต้องไม่มีงานอื่นที่มี `service_fifo_key` เดียวกันกำลังอยู่ในสถานะ `running` และยังไม่หมดอายุ `lease_expires_at`)

---

## 3. ข้อกำหนดส่วนต่อประสานหลัก (Core Go Interfaces)

### 3.1 `ComposeDeployer` Interface (แยก Moby v29 ออกจาก Compose v5 SDK)
```go
package engine

import "context"

type DeployOptions struct {
	StackDir       string            `json:"stack_dir"`
	ProjectName    string            `json:"project_name"`
	ComposeFiles   []string          `json:"compose_files"`
	EnvFiles       []string          `json:"env_files"`
	PullPolicy     string            `json:"pull_policy"` // always, missing, never
	RemoveOrphans  bool              `json:"remove_orphans"`
	ScaleOverrides map[string]int    `json:"scale_overrides,omitempty"`
}

type ComposeDeployer interface {
	ConfigResolved(ctx context.Context, opts DeployOptions) ([]byte, error)
	Up(ctx context.Context, opts DeployOptions, logSink func(line string)) error
	Down(ctx context.Context, opts DeployOptions, removeVolumes bool) error
	Ps(ctx context.Context, projectName string) ([]ServiceStatus, error)
}
```
*หมายเหตุทางวิศวกรรม:* Implementation ของ `ComposeDeployer` บน Host Agent จะเรียกใช้งานไบนารี `compose-runner` ผ่าน `exec.CommandContext` และแลกเปลี่ยนข้อมูลผ่าน JSON-RPC over `stdin`/`stdout` เพื่อป้องกันไม่ให้ `os.Exit(1)` ใน Cobra CLI ทำให้ Host Agent หลักหยุดทำงาน

### 3.2 `ProxyDriver` Interface (Pluggable Reverse Proxy)
```go
package proxy

import "context"

type RouteSpec struct {
	RouteID          string   `json:"route_id"`
	Domains          []string `json:"domains"`
	UpstreamAddrs    []string `json:"upstream_addrs"` // e.g. ["172.18.0.5:8080"]
	EnableTLS        bool     `json:"enable_tls"`
	ChallengeType    string   `json:"challenge_type"` // http-01, dns-01
	DNSProvider      string   `json:"dns_provider,omitempty"`
	RetryAttempts    int      `json:"retry_attempts"`
	DialTimeoutMs    int      `json:"dial_timeout_ms"`
}

type ProxyDriver interface {
	Name() string // "caddy" or "traefik"
	ApplyRoute(ctx context.Context, spec RouteSpec) error
	SwitchUpstreams(ctx context.Context, routeID string, newAddrs []string) error
	RemoveRoute(ctx context.Context, routeID string) error
	HealthCheck(ctx context.Context) error
}
```

---

## 4. ข้อกำหนดโปรโตคอลสตรีมมิงและ API (Wire Protocols)

### 4.1 การถอดรหัส Container Logs (`Tty: false`) และ SSE
เมื่อคอนเทนเนอร์ปิดโหมด TTY ข้อมูลจาก Docker API `GET /containers/{id}/logs` จะส่งเฟรมที่มี Header ขนาด $8\text{ ไบต์}$ นำหน้าแต่ละข้อความ:
* **Byte $0$:** ประเภทสตรีม (`0x01` = `stdout`, `0x02` = `stderr`)
* **Bytes $1\text{--}3$:** Padding (`0x00, 0x00, 0x00`)
* **Bytes $4\text{--}7$:** ขนาดของ Payload ถัดไปในรูปแบบ `uint32` Big-Endian

Host Agent ต้องใช้ `stdcopy.StdCopy` เพื่อแยก `stdout` และ `stderr` ออกจากกัน ห่อหุ้มเป็นโครงสร้าง JSON พร้อมลำดับเหตุการณ์ (`seq_id`) และส่งกลับไปยัง Browser ผ่าน **HTTP/2 Server-Sent Events (SSE)** โดยรองรับ Header `Last-Event-ID` เพื่อให้สามารถกู้คืน Log ที่ขาดหายไปได้ทันทีเมื่อเครือข่ายหลุดชั่วคราว

### 4.2 โปรโตคอล Web Terminal (`@xterm/xterm` + Resize)
การเชื่อมต่อ WebSocket สำหรับ Interactive Exec Session ใช้เฟรมไบนารีที่ขึ้นต้นด้วย Control Byte $1\text{ ไบต์}$:
* `0x00` + `[raw bytes]`: ข้อมูลคีย์บอร์ด (`stdin`) หรือผลลัพธ์หน้าจอ (`stdout`/`stderr`)
* `0x01` + `{"cols": 120, "rows": 36}`: คำสั่งปรับขนาดหน้าจอ ซึ่ง Agent จะนำไปเรียก Docker API `POST /exec/{id}/resize?h=36&w=120`

---

## 5. ข้อกำหนดความมั่นคงปลอดภัยและมาตรวัดระบบ (Security & Telemetry Specs)

### 5.1 เกราะป้องกัน 4 ชั้น (Defense-in-Depth Specifications)
1. **Kernel-Level Confinement (`os.OpenRoot`):** ทุกการเข้าถึงไฟล์บน Host Agent ต้องเรียกผ่าน `os.OpenRoot(stackDir)` (Go 1.24.3+) เพื่อป้องกัน `..`, Symlink Traversal และ TOCTOU Race Conditions โดยเปิด Root แยกราย Stack
2. **Strict Regex Allowlist:** ชื่อ `project`, `stack` และ `service` ต้องผ่านการตรวจสอบด้วย `^[a-z0-9][a-z0-9_-]{0,62}$` ในทุก Endpoint (Read, Write, Delete) และอนุญาตเขียนได้เฉพาะชื่อไฟล์ในรายการ `{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml", ".env"}`
3. **Zero Shell Execution:** ห้ามใช้ `sh -c` หรือ `bash -c` ในโค้ดของระบบโดยเด็ดขาด คำสั่งภายนอกทั้งหมด (`git`, `restic`, `pg_dump`, `compose-runner`) ต้องเรียกผ่าน `exec.CommandContext(ctx, binaryPath, args...)`
4. **System Directory Bind Mount Denylist:** ตัวตรวจสอบ Compose YAML ก่อนรันจะปฏิเสธการ Mount Path ระบบปฏิบัติการ (`/`, `/etc`, `/proc`, `/sys`, `/dev`, `/boot`, `/root`, `/var/run/docker.sock`) เว้นแต่ได้รับสิทธิ์ระดับ `PlatformSuperAdmin`

### 5.2 Envelope Encryption (KEK / DEK)
* **Master Key Encryption Key (KEK):** ขนาด $32\text{ ไบต์}$ ($256\text{-bit}$) โหลดจาก Environment Variable (`CC_MASTER_KEK`) หรือ External KMS ห้ามบันทึกลงฐานข้อมูล
* **Tenant Data Encryption Key (DEK):** สร้างแยกตาม Organization ด้วย `crypto/rand` ขนาด $32\text{ ไบต์}$ และเข้ารหัสด้วย KEK
* **Secret Encryption:** เข้ารหัสค่าความลับแต่ละรายการด้วย `AES-256-GCM` พร้อม Nonce แบบสุ่มขนาด $12\text{ ไบต์}$ ($96\text{-bit}$) สำหรับทุกการบันทึกหรือแก้ไข

### 5.3 สูตรคำนวณ Cgroups v2 Telemetry บน Host Agent
* **หน่วยความจำใช้งานจริง (Working Set Memory):**
  $$\text{Memory}_{\text{actual}} = \text{memory.current} - \text{memory.stat}[\text{inactive\_file}]$$
  *หมายเหตุ:* หากค่า `memory.stat[shmem]` มีสัดส่วนเกิน $25\%$ ของ $\text{Memory}_{\text{actual}}$ (มักพบใน PostgreSQL/Redis ที่ใช้ `/dev/shm`) ระบบจะแสดงป้ายแจ้งเตือน `High Shmem Usage` บนหน้าจอ
* **อัตราการถูกบีบความเร็ว CPU (CFS Throttling Ratio):**
  $$\text{ThrottleRate} = \frac{\text{nr\_throttled}}{\text{nr\_periods}} \times 100\%$$
  หาก $\text{ThrottleRate} > 5\%$ ระบบจะแจ้งเตือนให้ผู้ใช้เพิ่มค่า `deploy.resources.limits.cpus`