# สรุปแนวทางพัฒนา โมดูล ความสามารถของระบบ และแผนต่อยอดในอนาคต
## แพลตฟอร์มจัดการ Docker Compose แบบ Web UI (ComposeControl)

**รหัสเอกสาร:** DOC-05-MODULES-AND-CAPABILITIES  
**เวอร์ชัน:** 1.0

---

## 1. ตารางสรุปความสามารถของระบบ (System Capabilities Matrix)

ComposeControl ผสานความสามารถของ **Portainer** (การจัดการทรัพยากร Docker ระดับล่าง) และ **Dokploy** (การ Deploy แอปพลิเคชันแบบ PaaS) พร้อมยกระดับด้วยฟีเจอร์เชิงสถาปัตยกรรมสมัยใหม่:

| หมวดหมู่ความสามารถ | ความสามารถฝั่ง Portainer (Infra Ops) | ความสามารถฝั่ง Dokploy (PaaS & Deploy) | นวัตกรรมเพิ่มเติมใน ComposeControl |
| :--- | :--- | :--- | :--- |
| **Stack & Compose** | สร้าง/แก้ไข/หยุด/ลบ Stack, ดูรายการ Services | Deploy จาก Git หรือ Compose Editor | **File-First 100%** (`/opt/stacks`), สลับใช้ CLI ได้ไม่ติด *Limited Control*, Env Precedence + Resolved Preview |
| **Docker Resources** | CRUD ครบทั้ง Container, Image, Volume, Network | จัดการระดับ Application/Service เป็นหลัก | Volume File Browser ผ่าน Archive API, Network `internal: true` Wizard, Docker Engine v29 Auto-Negotiation |
| **Observability** | Live Logs, Interactive Console, Container Stats | Deployment Build Logs, Basic Resource Graphs | `stdcopy` 8-Byte Demux + SSE `Last-Event-ID`, Terminal Auto-Resize, Direct Cgroups v2 (`shmem` & CFS Throttling) |
| **Build & GitOps** | ไม่มี Build Engine ในตัว | GitHub/GitLab Webhook, Railpack/Dockerfile | Dedicated Build Server (Zone 3) แยกภาระ Compile, Watch Paths สำหรับ Monorepo, PR Preview Environments |
| **Reverse Proxy & SSL** | ต้องตั้งค่า Proxy เองภายนอก | Traefik v3 Labels + Let's Encrypt | **Pluggable Proxy** เลือกได้ทั้ง Caddy v2 (Zero-Socket Admin API) และ Traefik v3 + Wildcard DNS-01 |
| **Zero-Downtime** | ต้องเปิด Swarm Mode (`start-first`) | อยู่ในช่วงพัฒนา/พึ่งพา Swarm | **Non-Swarm 4-Step Rolling Update** ($0$ Failed Requests ที่ $10\text{ req/s}$) + Healthcheck Gate + Auto-Rollback |
| **Multi-Host & Migration** | Agent (`:9001`) หรือ Edge Polling (`:8000`) | SSH Remote Servers หรือ Swarm | **Outbound mTLS + yamux/gRPC** ทะลุ NAT ทันที + **Portainer Bridge & Adoption** รับช่วงต่อจาก Portainer เดิม |
| **Security & Backup** | RBAC (เฉพาะรุ่น BE เสียเงิน), ไม่มีระบบ Backup | Basic Auth, S3 Volume/DB Backup | **Casbin Domain RBAC ฟรี**, Envelope Encryption (KEK/DEK), เกราะ 4 ชั้น (`os.OpenRoot`), Logical Dump + Restic |

---

## 2. รายละเอียดโครงสร้างทั้ง 20 โมดูลของระบบ (Modular Architecture)

ระบบแบ่งออกเป็น **5 กลุ่มโมดูลหลัก (20 โมดูลย่อย)** เพื่อแยกขอบเขตความรับผิดชอบและทดสอบแยกส่วนได้อย่างอิสระ:

### กลุ่ม A: Control Plane Core Modules (Zone 1 — 8 โมดูล)
1. **`auth-rbac`:** จัดการการยืนยันตัวตน (Local Argon2id Password, OIDC/SSO, JWT/Session Cookie) และระบบควบคุมสิทธิ์ **Casbin Domain-Scoped RBAC** (`org:project:env`) พร้อม Object-Level Authorization Middleware ป้องกัน IDOR (CWE-639)
2. **`org-hierarchy`:** จัดการโครงสร้างลำดับชั้น `Organization -> Project -> Environment -> Resource` และการแบ่งโควตาทรัพยากร
3. **`secrets-vault`:** ระบบเข้ารหัส **Envelope Encryption** (Master KEK นอก DB + Tenant DEK + AES-256-GCM), การสืบทอดตัวแปรตามลำดับชั้น (Variable Scoping) และการปิดบังค่าความลับ (Secret Masking) ใน Logs
4. **`job-orchestrator`:** ตัวจัดการคิวงานแบบ Dual-Mode (`river` บน PostgreSQL และ Lease Adapter บน SQLite WAL) รองรับ Per-Server Concurrency, Per-Service FIFO, Job Cancellation และการกู้สถานะอัตโนมัติเมื่อ Worker ล่ม
5. **`tunnel-hub`:** ศูนย์รวมรับการเชื่อมต่อขาเข้าจาก Outbound Agents ผ่าน `mTLS + yamux/gRPC` จัดการ Ed25519 Certificate Authority, Heartbeat และสร้างคำสั่งติดตั้ง Agent แบบ One-Line Script
6. **`gitops-webhook`:** เชื่อมต่อ GitHub App, GitLab, Bitbucket และ Generic Git ตรวจสอบลายเซ็น HMAC-SHA256 คัดกรองการเปลี่ยนแปลงด้วย Watch Paths และควบคุมวงจรชีวิต PR Preview Deployments
7. **`template-engine`:** ตัวแปลแม่แบบ 2 มาตรฐาน (Dual-Format Parser) รองรับทั้ง **Dokploy Blueprint** (`docker-compose.yml` + `template.toml` พร้อมตัวแปร `${domain}`, `${password:32}`, `${jwt:...}`) และ **Portainer App Templates v3 JSON**
8. **`audit-telemetry`:** บันทึก Immutable Audit Logs (ระบุผู้กระทำ เวลา IP และ YAML Diff ก่อน-หลัง) พร้อมส่งการแจ้งเตือนไปยัง Slack, Discord, Telegram และ Webhook

### กลุ่ม B: Managed Host Agent Modules (Zone 2 — 7 โมดูล)
9. **`engine-client`:** ห่อหุ้ม `github.com/moby/moby/client` v29 (Auto API Negotiation) สำหรับจัดการ Container, Image, Volume, Network, Archive File Browser และ Docker Events Watcher
10. **`compose-runner`:** โมดูลแยก (รันเป็น Isolated Helper Subprocess ผ่าน JSON-RPC) ห่อหุ้ม Compose v5 SDK จัดการ File-First Stacks ใน `/opt/stacks`, แสดงผลลัพธ์ `compose config` และสแกน Stack เดิมบนโฮสต์
11. **`secure-fs`:** ระบบจัดการไฟล์ปลอดภัยระดับ Kernel ผ่าน `os.OpenRoot` แยกราย Stack บังคับใช้ Regex Allowlist ทุก Endpoint และตรวจสอบ System Bind Mount Denylist
12. **`stream-mux`:** ถอดเฟรม 8-Byte Header (`stdcopy.StdCopy`) ส่งออกเป็น HTTP/2 SSE (`Last-Event-ID`) และจัดการ Web Terminal PTY Attach + Resize Protocol
13. **`proxy-driver`:** Pluggable Interface สำหรับสร้าง Routing Rules, Wildcard ACME DNS-01 (Cloudflare, Route53, OVH) และสลับ Upstream แบบ Zero-Downtime สำหรับ **Caddy v2** และ **Traefik v3**
14. **`rollout-controller`:** ควบคุมวงจร Zero-Downtime Rolling Update 4 ขั้นตอน ตรวจสอบ Static YAML Pre-Flight (เตือน `container_name` และ Static `ports:`) และสั่ง Auto-Rollback เมื่อ Healthcheck ล้มเหลว
15. **`host-ops`:** เก็บข้อมูล Cgroups v2 Metrics โดยตรง ตรวจสอบ Log Driver (`json-file` vs `local`) รัน Logical DB Dump + Restic/Rclone Backup และควบคุม Self-Upgrade (`platform-upgrader` + `flock`)

### กลุ่ม C: Build & Security Pipeline Modules (Zone 3 — 2 โมดูล)
16. **`build-agent`:** รัน Railpack (Mise + BuildKit LLB), Dockerfile หรือ Compose Build ควบคุม BuildKit Garbage Collection (เผื่อพื้นที่ดิสก์ $10\text{ GB}$) และ Push Image ขึ้น Registry
17. **`security-scanner`:** ผสาน Trivy / Grype สำหรับสแกนช่องโหว่ CVE ใน Container Image และทำ Compose Security Linting ก่อนสั่ง Deploy

### กลุ่ม D: Interoperability & Migration Modules (1 โมดูล)
18. **`portainer-bridge`:** โมดูลเชื่อมต่อและรับช่วงต่อจาก Portainer.io เดิม รองรับทั้งโหมดควบคุมร่วมชั่วคราว (API Proxy) และโหมดย้ายข้อมูลเข้าสู่ File-First Agent

### กลุ่ม E: Embedded Web UI Modules (2 โมดูล)
19. **`web-ide`:** React + TypeScript SPA ฝังใน Go Binary (`//go:embed`) ประกอบด้วย `monaco-yaml` + Schema Validation, แท็บแยก Env Precedence + Resolved Preview, `xterm.js` Terminal และ Virtualized Log Viewer
20. **`topology-visualizer`:** แผนผังเชื่อมโยง Service, Network และ Volume แบบอินเทอร์แอกทีฟด้วย `@xyflow/react` + `elkjs` พร้อมหน้าจอติดตามสถานะ Rolling Update และ Multi-Host Fleet

---

## 3. แนวทางการเชื่อมต่อและรับช่วงต่อจาก Portainer.io เดิม

โมดูล **`portainer-bridge`** ช่วยให้องค์กรที่ใช้งาน Portainer.io อยู่เดิมสามารถเปลี่ยนผ่านได้โดยไม่มี Downtime ผ่านขั้นตอน 3 ระยะ:

1. **ขั้นที่ 1: เชื่อมต่อแบบ Co-existence (Read & Control via API)**
   * ผู้ดูแลระบบกรอก URL ของ Portainer เดิมและ API Access Token (`X-API-Key`)
   * ระบบจะซิงก์รายการ Environments (`/api/endpoints`) และ Stacks (`/api/stacks`) มาแสดงในหน้าจอเดียวกับโหนดใหม่ ทำให้สั่ง Start/Stop/Restart ดู Logs และเข้า Console ผ่าน Portainer API Proxy ได้ทันที
2. **ขั้นที่ 2: ตรวจสอบความพร้อมอัตโนมัติ (Migration Readiness Audit)**
   * ระบบดึงไฟล์ YAML ของแต่ละ Stack ผ่าน `/api/stacks/{id}/file` และวิเคราะห์ความเข้ากันได้ เช่น การตรวจสอบ Relative Bind Mounts, External Networks, Environment Variables และสถานะ *Limited Control*
3. **ขั้นที่ 3: ย้ายเข้าสู่ Native File-First Agent (Guided Cutover)**
   * ผู้ใช้ติดตั้ง Outbound Host Agent บนโฮสต์เป้าหมาย (รันคู่ขนานกับ Portainer Agent ได้ทันที)
   * ระบบสร้างโฟลเดอร์ `/opt/stacks/<project>/<stack>/` เขียนไฟล์ `compose.yaml` และ `.env` อย่างถูกต้อง และโอนย้ายความเป็นเจ้าของ Stack มายัง Native Agent โดยไม่หยุดการทำงานของคอนเทนเนอร์เดิม

---

## 4. มาตรฐานและแนวทางการพัฒนา (Engineering Guidelines)

* **ห้ามใช้ `sh -c` เด็ดขาด:** ทุกการเรียกโปรเซสภายนอกต้องส่งอาร์กิวเมนต์เป็น Slice ผ่าน `exec.CommandContext`
* **ห้ามเรียก Cobra `Execute()` ใน Agent:** เพื่อป้องกันการเกิด `os.Exit(1)` ที่ทำให้โหนดหลุดการเชื่อมต่อ
* **ปกป้องข้อมูลบน Host Disk:** เมื่อผู้ใช้กดลบ Stack ผ่านหน้าเว็บ ระบบจะลบเฉพาะคอนเทนเนอร์และเครือข่ายที่สร้างโดย Compose แต่ **ห้ามลบโฟลเดอร์ Bind Mount ข้อมูลบนดิสก์อัตโนมัติ** เว้นแต่ผู้ใช้ยืนยันการลบข้อมูลแบบเจาะจง
* **On-Demand Metrics Streaming:** สตรีมข้อมูล Cgroups v2 ความถี่สูงเฉพาะเมื่อมีผู้เปิดหน้า Dashboard ดูโหนดนั้น เพื่อประหยัด CPU Overhead ของโฮสต์ได้ถึง $\approx 20\%$

---

## 5. แผนต่อยอดในอนาคต (Future Enhancements — Post v1.0)

1. **Lightweight Kubernetes (K3s) Connector:** เพิ่ม Agent Adapter สำหรับคลัสเตอร์ K3s ขนาดเล็ก เพื่อให้ทีมที่เติบโตจาก Docker Compose สามารถ Deploy ขึ้น K3s ได้ด้วยแนวคิด File-First GitOps เดียวกัน
2. **AI-Assisted Compose & Failure Diagnostics:** ผสาน LLM Analyzer (รองรับ Local Ollama และ Cloud API) เพื่อวิเคราะห์สาเหตุ CrashLoop/OOM-Kill จาก Log และแนะนำการปรับแต่งไฟล์ `compose.yaml` หรือ Resource Limits อัตโนมัติ
3. **Multi-Region Anycast & Geo-Routing:** ขยาย `ProxyDriver` ให้รองรับการตั้งค่า Global Load Balancing ข้ามภูมิภาค (GeoDNS + Health-based Failover) สำหรับแอปพลิเคชันที่รันบนหลายโหนดข้ามทวีป
4. **FinOps & Resource Right-Sizing Telemetry:** วิเคราะห์ประวัติการใช้ CPU/Memory จาก Cgroups v2 ย้อนหลัง $30\text{ วัน}$ เพื่อแนะนำการลดขนาดสเปก VPS หรือ Container Limits ที่ตั้งสูงเกินจริง
5. **Terraform / OpenTofu Provider:** พัฒนา Official Provider สำหรับ ComposeControl เพื่อให้ทีม Infrastructure-as-Code สามารถสร้าง Organization, Project, Environment และผูกโหนดผ่านโค้ด Terraform ได้โดยตรง