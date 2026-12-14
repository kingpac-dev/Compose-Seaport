# พิมพ์เขียวสถาปัตยกรรมระบบ (System Blueprint)
## แพลตฟอร์มจัดการ Docker Compose แบบ Web UI (ComposeControl)

**รหัสเอกสาร:** DOC-03-SYSTEM-BLUEPRINT  
**เวอร์ชัน:** 1.0  
**สถาปัตยกรรมหลัก:** File-First 3-Zone Hybrid Control Plane + Outbound Multiplexed Agent

---

## 1. หลักการออกแบบสถาปัตยกรรม (Architectural Principles)

1. **File-First Source of Truth:** ไฟล์ `compose.yaml` และ `.env` บนดิสก์ของโหนดรันงาน (`/opt/stacks/<project>/<stack>/`) คือแหล่งความจริงสูงสุด ระบบสามารถซิงก์สถานะสองทางระหว่าง Web UI, Git Repository และคำสั่ง `docker compose` บน CLI ได้โดยไม่เกิดสถานะ *Limited Control*
2. **Zero-Trust Outbound Connectivity:** โหนดรันงาน (Managed Nodes) และโหนด Build ไม่จำเป็นต้องเปิดพอร์ตขาเข้า (Inbound Ports) ใดๆ สู่สาธารณะ การสื่อสารทั้งหมดเริ่มต้นจาก Agent เชื่อมต่อขาออกไปยัง Control Plane ผ่าน `mTLS + yamux/gRPC` บนพอร์ต `443`
3. **Progressive Scalability:** สถาปัตยกรรมชุดเดียวรองรับการขยายตัวตั้งแต่ Single-Node VPS เครื่องเดียวไปจนถึง Multi-Host Fleet ข้ามภูมิภาคและ Docker Swarm Cluster โดยไม่ต้องรื้อโครงสร้างระบบใหม่
4. **Workload & Blast-Radius Isolation:** แยกศูนย์กลางควบคุม (Zone 1) ออกจากโหนดรันแอปพลิเคชันจริง (Zone 2) และแยกภาระงาน Compile โค้ดหนักๆ ไปยัง Dedicated Build Server (Zone 3)
5. **Redis-less Transactional State:** ลดชิ้นส่วนโครงสร้างพื้นฐานที่ต้องดูแลโดยใช้ฐานข้อมูลเชิงสัมพันธ์ (PostgreSQL / SQLite WAL) เป็นทั้งที่เก็บสถานะและระบบคิวงานแบบ Atomic

---

## 2. สถาปัตยกรรม 3 โซน (3-Zone Hybrid Control Plane Topology)

![3-Zone Hybrid Control Plane Topology](assets/02-3zone-architecture.jpg)

```text
====================================================================================================
 ZONE 1: CONTROL PLANE ZONE (เปิดรับเฉพาะ Inbound HTTPS :443)
====================================================================================================
  [Web Browser] ---> HTTPS :443 ---> +-----------------------------------------------------------+
  (React + Monaco + xterm + xyflow)  | Reverse Proxy / Ingress (TLS Termination)                 |
                                     +-----------------------------+-----------------------------+
  [GitHub / GitLab Webhooks] --------------------------------------+
                                                                   v
  +------------------------------------------------------------------------------------------------+
  | ComposeControl Core Binary (Go 1.24.3+ Static Binary)                                          |
  |  +-------------------+  +-------------------+  +--------------------+  +--------------------+  |
  |  | Embedded Web UI   |  | Core REST/SSE API |  | Casbin Domain RBAC |  | Envelope Vault     |  |
  |  | (//go:embed)      |  | & Portainer Bridge|  | (org:project:env)  |  | (KEK/DEK AES-GCM)  |  |
  |  +-------------------+  +---------+---------+  +--------------------+  +--------------------+  |
  |                                   |                                                            |
  |  +--------------------------------v---------------------------------------------------------+  |
  |  | Dual-Mode Transactional Job Queue (PostgreSQL river / SQLite WAL Lease Adapter)          |  |
  |  +--------------------------------+---------------------------------------------------------+  |
  |                                   |                                                            |
  |  +--------------------------------v---------------------------------------------------------+  |
  |  | Reverse Tunnel Hub (Outbound mTLS Terminator + yamux Stream Multiplexer + Ed25519 PKI)    |  |
  |  +--------------------------------+--------------------------------------+------------------+  |
  +-----------------------------------|--------------------------------------|---------------------+
                                      ^                                      ^
            Outbound mTLS + yamux     |                                      | Outbound mTLS + yamux
            (:443 HTTP/2, Zero Port)  |                                      | (:443 HTTP/2)
======================================|======================================|======================
 ZONE 2: MANAGED RUNTIME NODE ZONE    |        ZONE 3: DEDICATED BUILD & REGISTRY ZONE
======================================|======================================|======================
  +-----------------------------------+----+     +---------------------------+--------------------+
  | Outbound Host Agent (Go Static Binary) |     | Outbound Build Agent (Go Static Binary)        |
  |  - secure-fs (os.OpenRoot /opt/stacks) |     |  - Railpack (Mise + BuildKit LLB)              |
  |  - engine-client (Moby v29 SDK)        |     |  - BuildKit Daemon + GC Controller             |
  |  - compose-runner (Subprocess JSON-RPC)|     |  - Trivy / Grype Image Scanner                 |
  |  - proxy-driver (Traefik v3 / Caddy v2)|     +---------------------------+--------------------+
  |  - rollout-controller (Zero-Downtime)  |                                 | Push Image + Tags
  |  - host-ops (Cgroups v2 + Restic)      |                                 v
  +-------------------+--------------------+     +------------------------------------------------+
                      | Unix Socket              | External Container Registry                    |
                      v                          | (GHCR / Docker Hub / Harbor / Self-Hosted)     |
  +----------------------------------------+     +---------------------------+--------------------+
  | Docker Engine v29 + Container Runtime  | <----------- Pull Image --------+
  |  - App Stacks (/opt/stacks)            |
  |  - Pluggable Reverse Proxy (80/443)    |
  |  - Socket Proxy (Read-Only Isolation)  |
  +----------------------------------------+
```

### 2.1 รายละเอียดหน้าที่ของแต่ละโซน
* **Zone 1 (Control Plane Zone):** ทำหน้าที่เป็นสมองกลาง จัดการผู้ใช้งาน สิทธิ์การเข้าถึง ฐานข้อมูล คิวงาน การรับ Webhook จาก Git และเป็นศูนย์รวมการเชื่อมต่อ Tunnel จาก Agent ทุกเครื่อง ในสภาพแวดล้อม Production จะไม่รันคอนเทนเนอร์แอปพลิเคชันของผู้ใช้ในโซนนี้
* **Zone 2 (Managed Runtime Node Zone):** เครื่องเซิร์ฟเวอร์ที่รันคอนเทนเนอร์จริง สามารถอยู่หลัง NAT หรือ Firewall ได้โดยไม่ต้องเปิดพอร์ตจัดการขาเข้า ตัว Host Agent จะคอยรับคำสั่งผ่าน Tunnel เพื่อเขียนไฟล์ Compose ลง `/opt/stacks` สั่งงาน Docker Engine v29 ตั้งค่า Reverse Proxy และสตรีมข้อมูลกลับสู่ศูนย์กลาง
* **Zone 3 (Dedicated Build & Registry Zone):** เครื่องสำหรับรับภาระงาน Build ซอร์สโค้ดโดยเฉพาะ เพื่อไม่ให้การใช้ CPU/RAM และ Disk I/O ระหว่างการ Compile ไปแย่งทรัพยากรของแอปพลิเคชันที่กำลังให้บริการลูกค้า เมื่อ Build เสร็จจะส่งอิมเมจขึ้น Container Registry พร้อมติด Tag เวอร์ชันสำหรับการ Rollback

---

## 3. โหมดการติดตั้ง 3 ระดับ (Progressive Deployment Topologies)

1. **โหมดที่ 1: Single-Node (All-in-One Local Mode)**
   * รัน Control Plane และ Local Agent บนเซิร์ฟเวอร์เครื่องเดียวกัน เชื่อมต่อ Docker Engine ผ่าน Unix Socket (`/var/run/docker.sock`) และใช้ฐานข้อมูล SQLite WAL
   * เหมาะสำหรับทีมขนาดเล็กหรือการเริ่มต้นใช้งานบน VPS เครื่องเดียว โดยยังคงใช้สถาปัตยกรรม File-First และคิวงานชุดเดียวกับโหมดใหญ่ทุกประการ
2. **โหมดที่ 2: Multi-Host Independent Nodes (แนะนำสำหรับ Production)**
   * แยก Control Plane บนเครื่องขนาดเล็ก (เช่น $2\text{ vCPU}, 2\text{ GB RAM}$) ควบคุม Runtime Nodes และ Build Servers หลายเครื่องแยกตาม Environment (`dev`, `staging`, `prod`) หรือแยกรายลูกค้า
   * หากโหนดลูกเครื่องใดเกิดปัญหา โหนดอื่นและ Control Plane ยังคงทำงานได้ตามปกติ
3. **โหมดที่ 3: Swarm Cluster (Optional Module)**
   * เปิดใช้งานเป็นทางเลือกเสริมเฉพาะกรณีที่ต้องการ Multi-Node Service Replica และ Overlay Load Balancing ข้ามโหนดโดยไม่บังคับเปิดเป็นค่าเริ่มต้น
   * ระบบมีตัวตรวจสอบอัตโนมัติเพื่อแจ้งเตือนหากโหนดเปิด `live-restore: true` (ซึ่งขัดแย้งกับ Swarm Mode)

---

## 4. สถาปัตยกรรมการสื่อสารหลายโฮสต์ (Multi-Host Transport Protocol)

### 4.1 กลไก Outbound mTLS + yamux/gRPC
* **การเริ่มต้นเชื่อมต่อ (Handshake):** Host Agent สร้างการเชื่อมต่อ TCP/TLS ขาออกไปยังพอร์ต `443` ของ Control Plane โดยใช้ใบรับรองไคลเอนต์ (Client Certificate) ที่ลงนามด้วย **Ed25519 PKI**
* **การแบ่งช่องสัญญาณ (Multiplexing):** บนการเชื่อมต่อ TLS เพียงเส้นเดียว ไลบรารี `hashicorp/yamux` จะสร้าง Virtual Streams อิสระได้นับพันช่องทางพร้อมกัน โดยแยกประเภททราฟฟิกชัดเจน:
  * *Control RPC Streams:* ส่งคำสั่ง JSON-RPC/gRPC (Deploy Stack, Restart Container, Update Proxy)
  * *Log & Event Streams:* สตรีม Logs แบบต่อเนื่องไม่บล็อกคำสั่งควบคุม
  * *Interactive PTY Streams:* ช่องทางความหน่วงต่ำสำหรับ Web Terminal (`stdin`/`stdout` + Resize Control)
  * *Metrics & File Transfer Streams:* ส่งข้อมูล Cgroups v2 และไฟล์ Backup/Archive

### 4.2 กลไกความทนทานและป้องกัน Reconnect Storm
* **Heartbeat & Keepalive:** ส่ง Ping ระดับ `yamux` ทุก $15\text{ วินาที}$ หากไม่ตอบสนองภายใน $45\text{ วินาที}$ จะถือว่า Session ขาดและรีเซ็ตการเชื่อมต่อ
* **Exponential Backoff + Full Jitter:** เมื่อ Control Plane รีสตาร์ท Agent จะไม่เชื่อมต่อกลับพร้อมกันในวินาทีเดียว แต่จะสุ่มหน่วงเวลาตามสูตร:
  $$\text{Delay} = \text{random}\left(0, \min(\text{Cap}, \text{Base} \times 2^{\text{attempt}})\right)$$
  โดยกำหนด $\text{Base} = 500\text{ ms}$ และ $\text{Cap} = 30\text{ s}$ เพื่อป้องกัน CPU Spike บน Tunnel Hub

---

## 5. กระแสข้อมูลและลำดับการทำงานหลัก (Core System Flows)

### 5.1 ลำดับการทำ Zero-Downtime Rolling Update (Non-Swarm)

![4-Step Non-Swarm Zero-Downtime Rolling Update](assets/04-zero-downtime-rollout.jpg)

```text
[Developer/Webhook]       [Control Plane]           [Host Agent]            [Traefik / Caddy]
        |                        |                       |                          |
        |-- 1. Trigger Deploy -->|                       |                          |
        |                        |-- 2. Enqueue Job ---->|                          |
        |                        |                       |-- 3. Pre-Flight Check -|
        |                        |                       |   (No static port/name)  |
        |                        |                       |-- 4. Start v2 Parallel ->| (Traffic 100% -> v1)
        |                        |                       |-- 5. Healthcheck Gate -->|
        |                        |                       |   (Wait /healthz OK)     |
        |                        |                       |-- 6. Cutover Routing --->| (Traffic 100% -> v2, ~0.2s)
        |                        |                       |-- 7. Drain Period (15s)->| (Finish in-flight reqs)
        |                        |                       |-- 8. Stop & Remove v1 -->|
        |<-- 9. Deployment OK ---|<-- 10. Report State --|                          |
```

* **กรณีเกิดความล้มเหลว (Auto-Rollback):** หากในขั้นตอนที่ 5 คอนเทนเนอร์ v2 ไม่ผ่านเกณฑ์ Healthcheck ภายใน `start_period` ตัว Host Agent จะทำลาย v2 ทิ้งทันทีและคง v1 ให้บริการต่อโดยที่ผู้ใช้งานไม่พบหน้าเว็บล่ม

### 5.2 สถาปัตยกรรมการเชื่อมต่อและย้ายระบบจาก Portainer.io เดิม

![Portainer.io Bridge & Zero-Downtime Migration](assets/06-portainer-migration-bridge.jpg)

```text
+-------------------------------------------------------------------+
| ComposeControl (Control Plane)                                    |
|  +-----------------------------+  +----------------------------+  |
|  | Portainer Bridge Module     |  | Native Tunnel Hub (mTLS)   |  |
|  +--------------+--------------+  +-------------+--------------+  |
+-----------------|-------------------------------|-----------------+
                  | (ระยะที่ 1: API Bridge)        | (ระยะที่ 2: Native Takeover)
                  v                               v
+-----------------------------------+   +---------------------------+
| Portainer.io Server (เดิม)        |   | Outbound Host Agent       |
|  - /api/endpoints                 |   |  - Read /opt/stacks       |
|  - /api/stacks/{id}/file          |   |  - Full File-First Ops    |
+-----------------+-----------------+   +-------------+-------------+
                  |                                   |
                  +----------------->+<---------------+
                                     |
                        +------------v------------+
                        | Managed Docker Host     |
                        | (Docker Engine v29)     |
                        +-------------------------+
```