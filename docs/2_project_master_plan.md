# แผนแม่บทโครงการ (Project Master Plan)
## โครงการพัฒนาแพลตฟอร์มจัดการ Docker Compose แบบ Web UI (ComposeControl)

**รหัสเอกสาร:** DOC-02-MASTER-PLAN  
**เวอร์ชัน:** 1.0  
**ระยะเวลาโครงการรวม:** 24 สัปดาห์ (แบ่งเป็น 4 ระยะพัฒนาหลัก)

---

## 1. วิสัยทัศน์และขอบเขตโครงการ (Project Vision & Scope)

### 1.1 วิสัยทัศน์โครงการ
สร้างแพลตฟอร์มบริหารจัดการ Docker Compose แบบ Web UI ที่รวมความละเอียดในการจัดการโครงสร้างพื้นฐานระดับล่างแบบ **Portainer** เข้ากับระบบ Deployment อัตโนมัติระดับ PaaS แบบ **Dokploy** บนสถาปัตยกรรมที่มีน้ำหนักเบา ปลอดภัยระดับ Production และรองรับการเชื่อมต่อรับช่วงต่อจาก Portainer.io เดิม

### 1.2 ขอบเขตงานที่รวมอยู่ในโครงการ (In-Scope)
* **Control Plane & Web IDE:** ศูนย์กลางบริหารจัดการแบบ Single Binary (Go + Embedded React SPA) รองรับทั้ง Single-Node (SQLite WAL) และ Multi-Host Cluster (PostgreSQL)
* **Infrastructure & Compose Operations:** การจัดการ Stack แบบ File-First (`/opt/stacks`), Container, Image, Volume (พร้อม File Browser), Network, Live Logs, Web Terminal และ Cgroups v2 Metrics
* **PaaS & Deployment Automation:** โครงสร้าง `Org -> Project -> Env`, GitOps Webhook, Railpack/Dockerfile Build, Dedicated Build Server, Pluggable Reverse Proxy (Traefik v3 / Caddy v2 + Auto-TLS) และ Zero-Downtime Rolling Update
* **Multi-Host & Interoperability:** Outbound mTLS + `yamux`/gRPC Agent สำหรับโหนดหลัง NAT/Firewall และโมดูล Portainer Bridge & Adoption สำหรับรับช่วงต่อจาก Portainer.io เดิม
* **Enterprise Security & Day-2 Operations:** Envelope Encryption (KEK/DEK), Casbin Domain RBAC, OIDC/SSO, Immutable Audit Logs, Dual-Path Backup (Logical DB Dump + Restic/Rclone) และ Zero-Interrupt Self-Upgrade

### 1.3 ขอบเขตงานที่อยู่นอกเหนือโครงการในระยะ v1.0 (Out-of-Scope)
* การเป็นระบบ Orchestration สำหรับ Kubernetes Cluster เต็มรูปแบบ (เช่น การจัดการ Helm Chart, Custom Resource Definitions หรือ K8s Pod Scheduling)
* การสร้างบริการ Managed Cloud IaaS (เช่น การจัดสรรเครื่อง Virtual Machine ใหม่ผ่าน API ของ AWS/GCP โดยตรง)

---

## 2. ตัวชี้วัดความสำเร็จหลัก (Key Performance Indicators - KPIs)

| หมวดหมู่ตัวชี้วัด | ตัวชี้วัด (Metric) | เป้าหมายเชิงปริมาณ (Target) | วิธีการตรวจวัด |
| :--- | :--- | :--- | :--- |
| **ประสิทธิภาพทรัพยากร** | หน่วยความจำ Control Plane ขณะว่าง (Idle RAM) | $\le 95\text{ MB}$ | วัดผ่าน `docker stats` / Cgroups v2 บนเครื่องทดสอบ |
| **ความเสถียรการ Deploy** | อัตราคำขอล้มเหลวระหว่าง Rolling Update | $0\text{ Failed Requests}$ ที่โหลด $10\text{ req/s}$ | ทดสอบด้วย k6 / Vegeta ระหว่างสลับเวอร์ชัน v1 $\rightarrow$ v2 |
| **การกู้คืนข้อมูล** | ระยะเวลาการ Restore Snapshot และความสมบูรณ์ข้อมูล | $\le 30\text{ วินาที}$ และข้อมูลสมบูรณ์ $100\%$ | ทดสอบ Automated Restore Verification บน PostgreSQL/Volume |
| **ประสิทธิภาพการ Build** | อัตราการลดขนาด Base Image ด้วย Railpack | ลดลง $\ge 35\%$ (Node.js) / $\ge 70\%$ (Python) | เปรียบเทียบขนาดอิมเมจที่สร้างจาก Railpack กับ Nixpacks |
| **ความมั่นคงปลอดภัย** | ช่องโหว่ระดับ Critical/High จากการสแกนโค้ดและ Pentest | $0\text{ ช่องโหว่}$ (CWE-22, CWE-78, CWE-639) | รัน Automated Security Suite, `govulncheck` และ Red-Team Test |

---

## 3. แผนการดำเนินงานแบ่ง 4 ระยะ (Phased Delivery Roadmap)

```text
[สัปดาห์ 1-6]        [สัปดาห์ 7-12]       [สัปดาห์ 13-18]      [สัปดาห์ 19-24]
Phase 1: Core MVP -> Phase 2: PaaS Core -> Phase 3: Multi-Host -> Phase 4: Enterprise
(File-First Engine,  (GitOps, Railpack,    (Outbound Agent,       (Casbin RBAC, OIDC,
 Docker v29/v5 SDK,   Traefik/Caddy Proxy,  Zero-Downtime Rollout, Topology UI, Portainer
 Logs, Term, IDE)     Postgres Queue)       Restic Backup, Cgroups) Bridge, Self-Upgrade)
```

### ระยะที่ 1: Core File-First Docker & Compose Engine (สัปดาห์ที่ 1--6)
* **เป้าหมายหลัก (Milestone):** ทดแทน Dockge และฟังก์ชันพื้นฐานของ Portainer บนโฮสต์เดี่ยวได้สมบูรณ์
* **รายการส่งมอบ (Deliverables):**
  1. โครงสร้าง Monorepo (`go.work`) แยก `control-plane`, `engine-client` (Moby v29) และ `compose-runner` (Subprocess คั่นผ่าน JSON-RPC)
  2. Dual-Mode Database Layer รองรับทั้ง SQLite WAL และ PostgreSQL พร้อมชุดทดสอบ CI คู่ขนาน
  3. ระบบจัดการ Stack แบบ File-First (`/opt/stacks`) พร้อม `os.OpenRoot` ราย Stack และ Regex Allowlist ทุก Endpoint
  4. ระบบจัดการ Container, Image, Volume (รวม File Browser) และ Network ครบวงจร
  5. Live Logs (`stdcopy` 8-byte header demux + HTTP/2 SSE + `Last-Event-ID`) และ Web Terminal (`xterm.js` + Resize Protocol)
  6. Embedded React Web IDE พร้อม `monaco-yaml` ผูก `compose-spec.json` และหน้าจอ Env Precedence + Resolved Preview
* **เกณฑ์ผ่านการทดสอบ (Exit Criteria):** นำเข้า Stack ที่รันอยู่เดิมบนเครื่องผ่าน Label `com.docker.compose.project` และสลับใช้งานระหว่าง Web UI กับ CLI ได้ $100\%$ โดยไม่ติด *Limited Control* และผ่านการทดสอบเจาะระบบ Path Traversal / Command Injection ทุก Endpoint

### ระยะที่ 2: PaaS & Deployment Layer (สัปดาห์ที่ 7--12)
* **เป้าหมายหลัก (Milestone):** ยกระดับสู่แพลตฟอร์ม Deploy แอปพลิเคชันและจัดการหลายโปรเจกต์ครบวงจรเทียบชั้น Dokploy
* **รายการส่งมอบ (Deliverables):**
  1. โครงสร้างลำดับชั้น `Organization -> Project -> Environment -> Resource`
  2. Dual-Mode Transactional Job Queue (PostgreSQL `river` + SQLite Lease Adapter) รองรับ Per-Server Concurrency และ Per-Service FIFO
  3. GitOps Integration (GitHub App, GitLab, Bitbucket, HMAC-SHA256 Webhook, Watch Paths)
  4. Build Engine รองรับ Railpack (Pinned Version), Dockerfile และ Compose Build
  5. Pluggable Reverse Proxy Driver (Traefik v3 และ Caddy v2 Admin API) พร้อม Wildcard ACME DNS-01
  6. ระบบจัดการ Secrets ด้วย Envelope Encryption (Master KEK นอก DB + Tenant DEK + AES-256-GCM)
* **เกณฑ์ผ่านการทดสอบ (Exit Criteria):** Push โค้ดขึ้น Git แล้วระบบ Build ด้วย Railpack และออก HTTPS Certificate อัตโนมัติได้ครบวงจร และเมื่อทดสอบฆ่าโปรเซส Worker (`SIGKILL`) กลางทาง คิวงานสามารถกู้คืนสถานะและทำงานต่อได้เองโดยไม่ค้าง

### ระยะที่ 3: Multi-Host Fleet, Zero-Downtime & Backups (สัปดาห์ที่ 13--18)
* **เป้าหมายหลัก (Milestone):** รองรับการขยายสเกลหลายเซิร์ฟเวอร์ข้ามเครือข่ายและมาตรฐานความเสถียรระดับ Production
* **รายการส่งมอบ (Deliverables):**
  1. Outbound Host Agent (`mTLS + yamux/gRPC + Ed25519 PKI`) พร้อม One-Line Onboarding Wizard และ Exponential Backoff + Full Jitter
  2. Dedicated Build Server (Zone 3) และระบบเชื่อมต่อ External Container Registry
  3. Zero-Downtime Rolling Update Controller 4 ขั้นตอน (Parallel Start $\rightarrow$ Healthcheck Gate $\rightarrow$ Traffic Cutover & Drain $\rightarrow$ Cleanup/Rollback) พร้อม Static YAML Pre-Flight Validator
  4. Dual-Path Backup & Restore System (Logical DB Dumps + Restic/Rclone S3) พร้อมการป้องกันไม่ลบ Bind Mount อัตโนมัติ
  5. Direct Cgroups v2 Telemetry Engine (คำนวณ Memory จริง, แจ้งเตือน `shmem`/`tmpfs`, CFS Throttling) และ Disk/Log Diagnostics
* **เกณฑ์ผ่านการทดสอบ (Exit Criteria):** เชื่อมต่อโหนดลูกหลัง NAT โดยไม่เปิดพอร์ตขาเข้าได้สำเร็จ, ทดสอบ Load Test $10\text{ req/s}$ ระหว่าง Rolling Update ได้ $0$ Failed Requests และทดสอบ Backup/Restore ข้ามเซิร์ฟเวอร์สำเร็จภายใน $\le 30\text{ วินาที}$

### ระยะที่ 4: Enterprise Governance, Portainer Bridge & Ecosystem (สัปดาห์ที่ 19--24)
* **เป้าหมายหลัก (Milestone):** ยกระดับสู่การใช้งานระดับองค์กรเต็มรูปแบบและรองรับการย้ายระบบจาก Portainer.io เดิม
* **รายการส่งมอบ (Deliverables):**
  1. Casbin Domain-Scoped RBAC (`org:project:env`), Object-Level Authorization Middleware, OIDC/SSO และ Immutable Audit Logs
  2. โมดูล **Portainer Bridge & Adoption** (เชื่อมต่อ Portainer API เดิมเพื่อควบคุมร่วมและทำ Guided Migration สู่ File-First)
  3. Visual Service Topology Graph ด้วย `@xyflow/react` + `elkjs`
  4. Dual-Format One-Click Template Catalog (รองรับทั้ง Dokploy `template.toml` และ Portainer v3 JSON)
  5. Trivy/Grype Security Scanner, PR Preview Deployments, Zero-Interrupt Self-Upgrader (`platform-upgrader` + `flock`) และ Optional Swarm Module
* **เกณฑ์ผ่านการทดสอบ (Exit Criteria):** ผ่านการทดสอบ Object-Level Authorization (ป้องกัน CWE-639 IDOR ระหว่างทีม), อัปเกรด Control Plane ผ่าน UI โดยแอปผู้ใช้ไม่หยุดชะงัก และย้าย Stack จาก Portainer.io เดิมมาควบคุมแบบ File-First ได้สำเร็จ

---

## 4. เช็กลิสต์เตรียมพร้อมก่อนเริ่มพัฒนา (Pre-Development Readiness Gate)

ก่อนเริ่มเขียนโค้ดบรรทัดแรก ทีมวิศวกรรมต้องตรวจสอบความพร้อมครบทั้ง 5 รายการ:
* [ ] **Gate 1 (Toolchain Pinning):** ตั้งค่า CI Environment ให้ใช้ Go 1.24.3+ (ปิดช่องโหว่ CVE-2025-22873), Docker Engine 29.x และ Docker Compose v5.x
* [ ] **Gate 2 (Workspace Isolation):** สร้าง `go.work` แยก `engine-client` (Moby v29) ออกจาก `compose-runner` (Compose v5 SDK Subprocess) เพื่อป้องกัน Dependency Conflict และ `os.Exit(1)` จาก Cobra
* [ ] **Gate 3 (Dual-DB CI Matrix):** ตั้งค่า GitHub Actions / GitLab CI ให้รัน Integration Tests บนทั้ง PostgreSQL 16+ และ SQLite WAL ในทุก Pull Request
* [ ] **Gate 4 (Security Linter Rules):** ตั้งค่า `golangci-lint` Custom Rules ห้ามใช้ `sh -c` ในโค้ด Agent และบังคับเข้าถึงไฟล์ Stack ผ่าน `os.Root` เท่านั้น
* [ ] **Gate 5 (VM Testbed):** เตรียมสภาพแวดล้อม Virtual Machine (KVM บน Linux หรือ Lima บน macOS) สำหรับทดสอบ Self-Upgrade, Restic Restore และ Zero-Downtime Proxy Cutover

---

## 5. ทะเบียนบริหารความเสี่ยงโครงการ (Project Risk Register)

| รหัสความเสี่ยง | รายละเอียดความเสี่ยง | โอกาสเกิด | ผลกระทบ | มาตรการลดความเสี่ยง (Mitigation Plan) |
| :--- | :--- | :---: | :---: | :--- |
| **RSK-01** | ความไม่สมมาตรของ Queue ระหว่าง PostgreSQL (`SKIP LOCKED`) กับ SQLite WAL | สูง | สูง | ออกแบบ `JobQueue` Interface แยกชัดเจน ใช้ `river` บน Postgres และ Lease-Table Polling (`BEGIN IMMEDIATE`) บน SQLite |
| **RSK-02** | Dependency ชนกันระหว่าง Moby v29 กับ Compose v5 SDK (`docker/cli v28.5.2`) | สูง | ปานกลาง | แยก `compose-runner` เป็น Helper Subprocess Binary สื่อสารผ่าน JSON-RPC over stdin/stdout |
| **RSK-03** | Reconnect Storm (Thundering Herd) เมื่อ Control Plane รีสตาร์ทขณะมีโหนดลูกจำนวนมาก | ปานกลาง | สูง | บังคับใช้ Exponential Backoff + Full Jitter ฝั่ง Agent แยก Pool สำหรับ Control RPC กับ Log Streams |
| **RSK-04** | ความต่างพฤติกรรม Rolling Cutover ระหว่าง Traefik v3 และ Caddy v2 | ปานกลาง | ปานกลาง | กำหนด Proxy Capability Matrix และรัน Load Test $10\text{ req/s}$ บนทั้ง 2 Driver ใน CI |
| **RSK-05** | ช่องโหว่ Path Traversal หรือ Command Injection ใน Host Agent (สิทธิ์เทียบเท่า Root) | ต่ำ | วิกฤต | บังคับใช้เกราะป้องกัน 4 ชั้น (`os.OpenRoot`, Allowlist, Zero `sh -c`, System Mount Denylist) และทำ Red-Team Audit ทุกเฟส |
| **RSK-06** | ความซับซ้อนในการนำเข้า Stack จาก Portainer.io เดิมที่มี Secret เข้ารหัสหรือ Relative Mount | ปานกลาง | ปานกลาง | พัฒนา Portainer Migration Wizard แบบ 3 ขั้นพร้อมโหมด Dry-Run ตรวจสอบความพร้อมก่อน Cutover |