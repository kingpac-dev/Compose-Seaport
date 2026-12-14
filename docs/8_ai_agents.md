# โครงสร้างทีมงานและการประสานงาน (AI Agents Team Structure)
## แพลตฟอร์มจัดการ Docker Compose แบบ Web UI (ComposeControl)

**รหัสเอกสาร:** DOC-08-AI-AGENTS-TEAM  
**เวอร์ชัน:** 1.0  
**รูปแบบการดำเนินงาน:** Spec-Driven Multi-Agent Orchestration พร้อมด่านตรวจคุณภาพอัตโนมัติ (Automated Quality & Security Gates)

---

## 1. ปรัชญาการจัดโครงสร้างทีม AI Agents

การพัฒนาแพลตฟอร์มที่รวมทั้ง Control Plane, Outbound Agent, Build Pipeline, Reverse Proxy และ Web IDE มีความซับซ้อนสูง หากใช้ AI Agent ตัวเดียวทำงานทั้งหมดจะเกิดภาวะบริบทล้น (Context Overflow) และละเมิดขอบเขตสถาปัตยกรรม ระบบจึงแบ่งทีมออกเป็น **9 AI Agents ผู้เชี่ยวชาญเฉพาะทาง** ที่ทำงานประสานกันผ่านเอกสารข้อกำหนดกลาง (Shared Specifications) และด่านตรวจสอบอัตโนมัติ (CI & Red-Team Gates)

---

## 2. แผนผังโครงสร้างและการประสานงานของทีม (Agent Topology)

```text
                        +---------------------------------------+
                        | Agent 01: Chief System Architect & PO |
                        | (Specs, ADR, Task Decomposition)      |
                        +-------------------+-------------------+
                                            | Assigns Tasks & Contracts
        +-------------------+---------------+---------------+-------------------+
        |                   |                               |                   |
        v                   v                               v                   v
+---------------+   +---------------+               +---------------+   +---------------+
| Agent 02:     |   | Agent 03:     |               | Agent 04:     |   | Agent 05:     |
| Control Plane |   | Host Agent &  |               | Proxy &       |   | Build, Backup |
| & DB/Queue    |   | Runtime (Go)  |               | Rollout Eng.  |   | & Day-2 Ops   |
+-------+-------+   +-------+-------+               +-------+-------+   +-------+-------+
        |                   |                               |                   |
        |           +-------+-------+               +-------+-------+           |
        |           | Agent 06:     |               | Agent 07:     |           |
        |           | Portainer     |               | Frontend Web  |           |
        |           | Bridge & Tpl  |               | IDE & Topo UI |           |
        |           +-------+-------+               +-------+-------+           |
        |                   |                               |                   |
        +-------------------+---------------+---------------+-------------------+
                                            | Pull Request / Artifacts
                                            v
                        +---------------------------------------+
                        | Agent 08: AppSec & Red-Team Auditor   |
                        | (Static Analysis, Pentest, CVE Check) |
                        +-------------------+-------------------+
                                            | Security Sign-Off
                                            v
                        +---------------------------------------+
                        | Agent 09: QA & Multi-Env E2E Verifier |
                        | (Dual-DB CI, 10 req/s Rollout, VM)    |
                        +---------------------------------------+
```

---

## 3. รายละเอียดบทบาทและข้อกำหนดของ AI Agents ทั้ง 9 ตำแหน่ง

### Agent 01: Chief System Architect & Product Owner Agent
* **บทบาทหลัก:** ผู้ควบคุมภาพรวมสถาปัตยกรรม แปลงความต้องการทางธุรกิจเป็น Technical Specifications ย่อย และรักษามาตรฐาน API Contracts ระหว่างทุกโมดูล
* **Input Artifacts:** รายงานวิจัย (`01_research_report.md`), แผนแม่บท (`02_project_master_plan.md`), Feature Requests
* **Output Artifacts:** Architecture Decision Records (ADRs), Interface Contracts (`.proto` / Go Interfaces), Task Breakdown ราย Sprint
* **ข้อบังคับเคร่งครัด (Guardrails):** ห้ามอนุมัติการออกแบบที่ขัดต่อหลัก File-First (`/opt/stacks`), ห้ามเปิด Inbound Port บนโหนดลูก และห้ามเพิ่ม Dependency ที่ไม่จำเป็น (เช่น Redis)

---

### Agent 02: Control Plane & Database/Queue Engineer Agent
* **บทบาทหลัก:** พัฒนาระบบศูนย์กลาง Control Plane (`cmd/control-plane` และ `internal/controlplane/*`) ครอบคลุม API Server, Casbin Domain RBAC, Envelope Encryption, Tunnel Hub และ Dual-Mode Job Queue
* **Input Artifacts:** Database Schema & Go Interfaces จาก Agent 01
* **Output Artifacts:** โค้ด Go ของ Control Plane, SQL Migrations (PostgreSQL & SQLite WAL), Unit & Integration Tests
* **ข้อบังคับเคร่งครัด (Guardrails):** โค้ดทุกส่วนต้องผ่านการทดสอบทั้งบน PostgreSQL (`river`) และ SQLite WAL (`BEGIN IMMEDIATE` Lease Queue); ห้าม Log ค่าความลับและต้องใช้ KEK/DEK AES-256-GCM เสมอ

---

### Agent 03: Host Agent & Docker/Compose Runtime Specialist Agent
* **บทบาทหลัก:** พัฒนา Outbound Host Agent (`cmd/host-agent`) และ Helper Subprocess (`cmd/compose-runner`) สำหรับควบคุม Docker Engine v29, Compose v5 SDK, File-First Stacks และ Live Streams
* **Input Artifacts:** Wire Protocol Specs และ `ComposeDeployer` Interface
* **Output Artifacts:** โค้ด Go ของ Host Agent และ `compose-runner`, `os.OpenRoot` File Manager, `stdcopy` Log Demuxer, PTY Terminal Handler
* **ข้อบังคับเคร่งครัด (Guardrails):** **ห้ามใช้ `sh -c` เด็ดขาด**, บังคับใช้ `os.OpenRoot` แยกราย Stack, เปิด API Version Negotiation บน Moby v29 และห้ามเรียก Cobra `Execute()` ในโปรเซส Agent

---

### Agent 04: Networking, Reverse Proxy & Rollout Automation Agent
* **บทบาทหลัก:** พัฒนาระบบ Pluggable Reverse Proxy (`Caddy v2` และ `Traefik v3`), ระบบออกใบรับรอง Wildcard ACME DNS-01 และวงจร Zero-Downtime Rolling Update 4 ขั้นตอน
* **Input Artifacts:** `ProxyDriver` Interface และ Rollout State Machine Specs
* **Output Artifacts:** Caddy Admin API Driver (`:2019/load`), Traefik Dynamic Config Driver, Static YAML Pre-Flight Validator, Rollout & Auto-Rollback Controller
* **ข้อบังคับเคร่งครัด (Guardrails):** ต้องบังคับผูก Caddy Admin API ไว้เฉพาะ Loopback (`127.0.0.1`), ล็อก DNS Provider Endpoints เพื่อป้องกัน SSRF และรับประกัน $0\text{ Failed Requests}$ ระหว่าง Cutover

---

### Agent 05: Build Pipeline, Backup & Day-2 Operations Agent
* **บทบาทหลัก:** พัฒนา Build Agent (`cmd/build-agent`) ด้วย Railpack + BuildKit, ระบบ Cgroups v2 Direct Telemetry, ระบบ Dual-Path Backup (Logical DB Dump + Restic/Rclone) และ Zero-Interrupt Self-Upgrader
* **Input Artifacts:** Build & Day-2 Operations Specs
* **Output Artifacts:** Railpack/BuildKit Runner + GC Controller, Cgroups v2 Metrics Collector, Logical Dump + Restic Backup/Restore Engine, `platform-upgrader` (`flock`)
* **ข้อบังคับเคร่งครัด (Guardrails):** ห้ามคัดลอกไฟล์ Volume ของฐานข้อมูลขณะกำลังรันโดยไม่ทำ Logical Dump, ห้ามลบโฟลเดอร์ Bind Mount อัตโนมัติเมื่อลบ Stack และต้องเผื่อพื้นที่ BuildKit GC $\ge 10\text{ GB}$

---

### Agent 06: Portainer Bridge & Template Ecosystem Specialist Agent
* **บทบาทหลัก:** พัฒนาโมดูลเชื่อมต่อและย้ายข้อมูลจาก Portainer.io เดิม (`internal/controlplane/bridge`) และตัวแปลแม่แบบแอปพลิเคชัน 2 มาตรฐาน (`template-engine`)
* **Input Artifacts:** Portainer REST API Specs, Dokploy `template.toml` Schema, Portainer App Templates v3 JSON Schema
* **Output Artifacts:** Portainer Co-existence API Proxy, Guided Migration Wizard Engine, Dual-Format One-Click Template Parser
* **ข้อบังคับเคร่งครัด (Guardrails):** การย้าย Stack จาก Portainer เดิมต้องมีขั้นตอน Dry-Run ตรวจสอบความพร้อมก่อนเสมอ และห้ามหยุดคอนเทนเนอร์เดิมระหว่างการโอนย้ายเข้าสู่ File-First

---

### Agent 07: Frontend Web IDE & Visual Topology Engineer Agent
* **บทบาทหลัก:** พัฒนา Web UI (`web/*`) ด้วย React 19 + TypeScript 5.x สำหรับฝังลงใน Go Binary ผ่าน `//go:embed`
* **Input Artifacts:** REST/SSE/WebSocket API Contracts จาก Agent 01 และ Agent 02
* **Output Artifacts:** `monaco-yaml` IDE + Env Precedence & Resolved Preview, Virtualized SSE Log Viewer, `@xterm/xterm` Web Terminal, `@xyflow/react` + `elkjs` Topology Visualizer
* **ข้อบังคับเคร่งครัด (Guardrails):** ห้ามใช้ `dangerouslySetInnerHTML` กับ Log Stream (ป้องกัน XSS), ต้องจัดการ Cleanup WebSocket/SSE เมื่อเปลี่ยนหน้าเพื่อป้องกัน Memory Leak

---

### Agent 08: AppSec & DevSecOps Red-Team Auditor Agent
* **บทบาทหลัก:** ตรวจสอบความมั่นคงปลอดภัยของซอร์สโค้ดทั้งหมด ทำ Static Analysis และเขียนชุดทดสอบเจาะระบบอัตโนมัติในทุก Pull Request
* **Input Artifacts:** ซอร์สโค้ดและ Pull Requests จาก Agents 02--07
* **Output Artifacts:** Security Audit Reports, Automated Penetration Test Suites (Path Traversal, Command Injection, IDOR, SSRF), SBOM & Trivy Scan Reports
* **ข้อบังคับเคร่งครัด (Guardrails):** มีสิทธิ์ **Veto (ยับยั้งการ Merge)** ทันทีหากพบการใช้ `sh -c`, การเข้าถึงไฟล์นอก `os.Root`, การขาด Object-Level RBAC หรือการรั่วไหลของ Secret

---

### Agent 09: QA Automation & Multi-Environment E2E Verification Agent
* **บทบาทหลัก:** บริหารจัดการสภาพแวดล้อมทดสอบอัตโนมัติ (Dual-DB CI Matrix และ KVM/Lima VMs) และรัน End-to-End Verification ก่อนปล่อย Release
* **Input Artifacts:** Build Artifacts จาก Agents 02--07 และ Security Sign-Off จาก Agent 08
* **Output Artifacts:** E2E Test Suites, Load Test Reports ($10\text{ req/s}$ Zero-Downtime Verification), Backup/Restore Timing Reports, Release Readiness Sign-Off
* **ข้อบังคับเคร่งครัด (Guardrails):** ห้ามอนุมัติ Release หากการทดสอบบน SQLite WAL หรือ PostgreSQL ตัวใดตัวหนึ่งล้มเหลว หรือหากอัตราความล้มเหลวระหว่าง Rolling Update $> 0\%$

---

## 4. ขั้นตอนการทำงานมาตรฐานระหว่าง Agents (Standard Operating Procedure - SOP)

1. **Step 1 (Spec & Contract):** `Agent 01` ออกเอกสาร Spec และ Interface Contract ของฟีเจอร์ใหม่
2. **Step 2 (Parallel Implementation):** `Agents 02--07` พัฒนาโค้ดในส่วนรับผิดชอบของตนแบบขนานภายใต้ `go.work` พร้อมเขียน Unit Tests
3. **Step 3 (Security Gate):** `Agent 08` รันกฎ Linter พิเศษ (`govulncheck`, ตรวจ `sh -c`, ตรวจ `os.OpenRoot`) และชุดทดสอบเจาะระบบ Red-Team หากไม่ผ่านจะส่งกลับให้ Agent เจ้าของโค้ดแก้ไขทันที
4. **Step 4 (E2E & Performance Gate):** `Agent 09` รันการทดสอบเต็มรูปแบบบน VM (ทดสอบเชื่อมต่อผ่าน Outbound mTLS, ยิง Load Test $10\text{ req/s}$ ระหว่าง Rolling Update และทดสอบ Restore ข้อมูล)
5. **Step 5 (Release & Documentation):** เมื่อผ่านทั้ง 2 Gates ระบบจะคอมไพล์ Static Binaries ทุกสถาปัตยกรรม (`linux/amd64`, `linux/arm64`) และอัปเดตเอกสารรุ่นอัตโนมัติ