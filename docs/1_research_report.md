# รายงานการวิจัยและวิเคราะห์โครงการ (Research Report)
## โครงการพัฒนาแพลตฟอร์มจัดการ Docker Compose แบบ Web UI (ComposeControl)

**รหัสเอกสาร:** DOC-01-RESEARCH  
**เวอร์ชัน:** 1.0 (ฉบับสมบูรณ์)  
**บริบทเวลาการวิจัย:** ปลายปี 2026 (อ้างอิง Docker Engine v29, Docker Compose v5, Go 1.24.3+)

---

## 1. บทสรุปผู้บริหาร (Executive Summary)

การบริหารจัดการคอนเทนเนอร์ในระบบนิเวศ Self-Hosted และองค์กรขนาดกลางถึงใหญ่ในปัจจุบันเผชิญกับภาวะ **"การแบ่งขั้วของเครื่องมือ" (Tooling Fragmentation)** ผู้ดูแลระบบและนักพัฒนาซอฟต์แวร์มักถูกบังคับให้ติดตั้งเครื่องมือจัดการ Docker สองตัวซ้อนกันบนเซิร์ฟเวอร์เดียวกัน:
1. **เครื่องมือกลุ่ม Infrastructure Managers (เช่น Portainer, Dockge, Arcane):** มีความเชี่ยวชาญในการควบคุมทรัพยากรระดับล่างของ Docker Engine (Container, Image, Volume, Network, Live Logs, Web Terminal) แต่ขาดเวิร์กโฟลว์ Deployment สมัยใหม่ เช่น การผูก Git Webhook, การ Build ซอร์สโค้ดอัตโนมัติ, การจัดการ Reverse Proxy + SSL แบบอัตโนมัติ และการทำ Zero-Downtime Rolling Update
2. **เครื่องมือกลุ่ม Self-Hosted PaaS (เช่น Dokploy, Coolify, Komodo):** มีความโดดเด่นด้านการ Deploy แอปพลิเคชันและการจัดกลุ่มหลายโปรเจกต์ แต่ขาดความละเอียดในการจัดการทรัพยากรระดับล่างของ Docker หรือใช้ทรัพยากรหน่วยความจำของ Control Plane สูงเกินความจำเป็น (เช่น Dokploy ใช้หน่วยความจำขณะว่างราว $350\text{--}450\text{ MB}$ และ Coolify ใช้ราว $500\text{--}700\text{ MB}$)

รายงานการวิจัยฉบับนี้ได้วิเคราะห์ภูมิทัศน์ตลาด ช่องโหว่ด้านความปลอดภัยที่เกิดขึ้นจริง บทเรียนความล้มเหลวทางสถาปัตยกรรม และจุดเปลี่ยนทางเทคโนโลยีในช่วงปี 2025--2026 เพื่อวางรากฐานการพัฒนา **ComposeControl** แพลตฟอร์มจัดการ Docker Compose แบบ **File-First Hybrid Control Plane + Outbound Multiplexed Agent** ที่รวมจุดแข็งของ Portainer และ Dokploy ไว้ในไบนารีเดียวที่มีน้ำหนักเบา (เป้าหมายหน่วยความจำขณะว่างราว $45\text{--}95\text{ MB}$) พร้อมรองรับการเชื่อมต่อและรับช่วงต่อจาก **Portainer.io เดิม** ได้อย่างราบรื่น

---

## 2. การวิเคราะห์จุดเปลี่ยนสำคัญของระบบนิเวศ Docker (2025--2026)

จากการสำรวจการเปลี่ยนแปลงเชิงโครงสร้างของเครื่องมือหลักในตลาด พบ 4 ปัจจัยเร่งที่สร้างโอกาสทางการตลาดและกำหนดข้อบังคับทางวิศวกรรมสำหรับซอฟต์แวร์ตัวใหม่:

### 2.1 การตรึงรุ่นของ Portainer CE และการมุ่งสู่ Kubernetes ใน Portainer BE 3.0
* **สถานการณ์:** Portainer Community Edition (CE) ถูกตรึงอยู่ที่สายพัฒนา 2.x โดยรุ่น 2.45 LTS จะสิ้นสุดการสนับสนุนในเดือนพฤษภาคม 2027 ขณะที่ฟีเจอร์ใหม่ทั้งหมดถูกย้ายไปยัง Portainer Business Edition (BE) 3.0 ซึ่งเป็นซอฟต์แวร์ปิดซอร์สที่เน้นการบริหารจัดการ Kubernetes เป็นหลัก
* **ผลกระทบ:** ผู้ใช้งาน Docker Compose ในระดับองค์กรและทีม DevOps ต้องการทางเลือกเปิดซอร์ส (Open Core / Open Source) ที่ให้ความสำคัญกับ Docker Compose เป็นอันดับหนึ่ง (Compose-First) โดยไม่บังคับให้ย้ายไปสู่ความซับซ้อนของ Kubernetes

### 2.2 การขยับ Minimum API Version ใน Docker Engine v29
* **สถานการณ์:** การเปิดตัว Docker Engine v29 มีการขยับค่า Minimum Supported API Version (จากเดิม v1.24 เป็น v1.44 ในรุ่น 29.0 และปรับเป็น v1.40 ในรุ่น 29.3)
* **ผลกระทบ:** เครื่องมือที่ Hardcode ค่า API Version เก่าไว้ในโค้ด (เช่น Dockge รุ่นเก่า, Watchtower และไลบรารี `docker-modem` รุ่นก่อนปรับปรุง) หยุดทำงานทันทีเมื่อโฮสต์อัปเกรดเป็น Docker v29 ดังนั้นแพลตฟอร์มใหม่ต้องเปิดใช้ **Automatic API Version Negotiation** ผ่าน Moby v29 Client ตั้งแต่วันแรก

### 2.3 การยุติพัฒนา Nixpacks และการเปลี่ยนผ่านสู่ Railpack
* **สถานการณ์:** Nixpacks ยุติการพัฒนาหลักที่เวอร์ชัน v1.41.0 (ตุลาคม 2025) และถูกแทนที่ด้วย **Railpack** ซึ่งพัฒนาด้วยภาษา Go ร่วมกับ Mise และ BuildKit LLB
* **ผลกระทบ:** Railpack ตัดความจำเป็นในการแพ็กโฟลเดอร์ `/nix/store` ขนาดใหญ่ลงในอิมเมจผลลัพธ์ ช่วยลดขนาด Base Image ของ Node.js ลงได้ถึง $38\%$ และลดขนาดของ Python ลงได้ถึง $77\%$ รวมถึงรองรับการฉีดค่าความลับระหว่าง Build ผ่าน BuildKit Secrets อย่างปลอดภัย

### 2.4 บทเรียนจากช่องโหว่ความปลอดภัยระดับวิกฤต (CVE 2025--2026)
* **Path Traversal ใน Dockge (CVE-2026-73040, คะแนน CVSS $8.8$):** เกิดจากการตรวจสอบความถูกต้องของชื่อ Stack เฉพาะในเส้นทางขาเขียน (`save`) แต่ละเลยการตรวจสอบในเส้นทางขาอ่านและขาลบ ทำให้ผู้โจมตีสามารถอ่านหรือลบไฟล์นอกโฟลเดอร์ Stack ได้
* **Command Injection ใน Dokploy (รุ่นก่อน v0.30.0):** เกิดจากการนำค่าพารามิเตอร์ `serviceName` มาประกอบเป็นสตริงคำสั่งเชลล์โดยตรง
* **Path Traversal ใน Go `os.Root` (CVE-2025-22873):** พบช่องโหว่ในมาตรฐาน `os.OpenRoot` ของ Go 1.24 รุ่นแรกๆ ซึ่งได้รับการแก้ไขสมบูรณ์ใน Go 1.24.3+

---

## 3. การเปรียบเทียบคู่แข่งเชิงลึก (Competitive Landscape Matrix)

ตารางด้านล่างแสดงการวิเคราะห์เปรียบเทียบแพลตฟอร์มหลัก 6 รายในตลาดปลายปี 2026:

| มิติการเปรียบเทียบ | Portainer (CE 2.45 / BE 3.x) | Dokploy (v0.30--0.31) | Coolify (v4.x) | Dockge (v1.5.0) | Komodo (v2.3.x) | Arcane (v2.17.x) |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| **กลุ่มผลิตภัณฑ์** | Infra & K8s UI | Self-Hosted PaaS | All-in-One PaaS | Minimalist Compose | Distributed GitOps | Modern Docker UI |
| **Tech Stack หลัก** | Go + BoltDB + React | Next.js 16 + TS + Postgres | Laravel 12 + Postgres + Redis | TypeScript + Vue + Socket.io | Rust (Axum) + TS + MongoDB | Go + SvelteKit |
| **Idle RAM (Control Plane)** | ต่ำ ($\approx 60\text{--}100\text{ MB}$) | สูง ($350\text{--}450\text{ MB}$) | สูงมาก ($500\text{--}700\text{ MB}$) | ต่ำ ($\approx 80\text{--}120\text{ MB}$) | ปานกลาง (Image MongoDB $\approx 3\text{ GB}$) | ต่ำมาก ($\approx 45\text{--}80\text{ MB}$) |
| **การจัดเก็บ Compose** | เก็บใน BoltDB (นอก UI ติด Limited Control) | เก็บใน DB + เขียนไฟล์ลงดิสก์ | เก็บใน DB + Deploy ผ่าน SSH | **File-First** (`/opt/stacks`) | **File-First** / UI / Git Repo | **File-First** บนดิสก์ + Git Sync |
| **การเชื่อมต่อหลายโฮสต์** | Agent (`:9001`) หรือ Edge Poll + Chisel (`:8000`) | SSH Remote หรือ Docker Swarm | SSH Remote + Build Server | Multi-Agent ผ่าน Socket.io | Outbound Periphery Agent (Ed25519) | Direct Agent (`:3553`) หรือ Edge |
| **Reverse Proxy & Build** | ไม่มีในตัว | Traefik v3 + Railpack / Dockerfile | Traefik / Caddy + Railpack | ไม่มี Proxy; Compose Build | ไม่มี Proxy; Git-to-Docker Build | ไม่มี Proxy; Image Build พื้นฐาน |
| **สถานะสัญญาอนุญาต** | zlib (CE ตรึงรุ่น) / BE ปิดซอร์ส | Apache 2.0 + Enterprise Folder | Apache 2.0 (เปิด $100\%$) | MIT (หยุดออก Stable มี.ค. 2025) | GPL-3.0 (RBAC/Audit ฟรี) | BSD-3-Clause (OIDC ฟรี) |

### ข้อค้นพบสำคัญจากการวิเคราะห์คู่แข่ง
ไม่มีแพลตฟอร์มใดในตลาดปัจจุบันที่ตอบโจทย์ครบทั้ง 4 แกนพร้อมกัน ได้แก่:
1. **File-First Compose Operations** ที่แก้ไขบนดิสก์และ CLI ได้อิสระโดยไม่ติดสถานะ *Limited Control*
2. **Low-Footprint Go Control Plane + Outbound Multiplexed Agent** ที่ทะลุ NAT/Firewall ได้ทันทีโดยไม่พึ่ง Swarm หรือ SSH
3. **Full PaaS Workflow** (Multi-Project, GitOps, Railpack Build, Auto-TLS Pluggable Proxy, Zero-Downtime Rolling Update, Logical DB Backup)
4. **Enterprise Governance & Portainer Migration Bridge** ที่ช่วยให้องค์กรที่ใช้งาน Portainer อยู่เดิมสามารถเชื่อมต่อและย้ายระบบได้อย่างปลอดภัย

---

## 4. บทเรียนและกับดักทางสถาปัตยกรรม 4 ประการ (Architectural Traps)

จากการวิเคราะห์ปัญหาจริงใน Issue Tracker และรายงานความปลอดภัยของโครงการโอเพนซอร์สในตลาด พบกับดักทางวิศวกรรม 4 ข้อที่โครงการใหม่ต้องหลีกเลี่ยง:

1. **กับดักที่ 1: Compose Kidnapping และสถานะ Limited Control (บทเรียนจาก Portainer)**
   * *สาเหตุ:* การเก็บไฟล์ Compose ไว้ในฐานข้อมูลของ UI เพียงอย่างเดียว ทำให้ระบบไม่สามารถซิงก์กับ Stack ที่รันผ่าน CLI ภายนอกได้ และการจัดการ Relative Bind Mount จาก Git ผ่านคอนเทนเนอร์ชั่วคราว (`portainer-compose-unpacker`) มักทำให้โฟลเดอร์ Mount ว่างเปล่าหลังอัปเดต
   * *ทางออก:* ใช้สถาปัตยกรรม **File-First** เป็นแหล่งความจริงเดียว (Single Source of Truth) บนดิสก์ (`/opt/stacks/<project>/<stack>/`) ร่วมกับการอ่าน Label `com.docker.compose.project` เพื่อนำเข้า Stack เดิมมาจัดการได้เต็มสิทธิ์
2. **กับดักที่ 2: การผูกมัดกับ Docker Swarm และ SSH (บทเรียนจาก Dokploy & Coolify)**
   * *สาเหตุ:* Docker Swarm ไม่รองรับคีย์ `build:` ใน Compose, ขัดแย้งกับการตั้งค่า `live-restore: true` ของ Docker Daemon และทราฟฟิก Overlay ไม่เข้ารหัสเป็นค่าเริ่มต้น ขณะที่การสั่งงานผ่าน SSH มักติดนโยบาย Firewall ขององค์กรและเกิด Overhead เมื่อต้องเปิด Session สตรีมข้อมูลพร้อมกันจำนวนมาก
   * *ทางออก:* ใช้ **Outbound mTLS + yamux/gRPC Agent** บน Docker Engine แบบ Standalone เป็นมาตรฐานหลัก และแยก Swarm เป็นเพียงโมดูลทางเลือกเสริม
3. **กับดักที่ 3: คิวงานค้างเมื่อ Worker ล่ม (บทเรียนจาก Dokploy Issue #4461)**
   * *สาเหตุ:* การใช้ In-Memory Queue บนโปรเซส Web Server ทำให้เมื่อเกิดข้อผิดพลาดหรือ Worker ถูก OOM-Kill งานที่ค้างอยู่ในหน่วยความจำไม่สามารถถูกยกเลิกหรือกู้คืนสถานะได้ (ค้างอยู่ที่สถานะ `running` นานนับสิบชั่วโมง)
   * *ทางออก:* ใช้ **Transactional Job Queue บนฐานข้อมูล** (`SELECT ... FOR UPDATE SKIP LOCKED` บน PostgreSQL) ที่ผูกสถานะงานเข้ากับ Database Transaction หาก Worker ล่ม ระบบจะปลดล็อกและกู้คืนงานอัตโนมัติ
4. **กับดักที่ 4: ความไม่ปลอดภัยของ Docker Socket และ Backup ข้อมูลเสียหายแบบเงียบๆ**
   * *สาเหตุ:* การ Mount `/var/run/docker.sock:ro` ไม่ได้ป้องกันการสร้าง Privileged Container เพื่อยึดเครื่องโฮสต์ และการคัดลอกไฟล์ Volume ของฐานข้อมูลขณะกำลังรันอยู่ทำให้ข้อมูลเสียหายแบบเงียบๆ ได้สูงถึง $66.7\%$ (รอดชีวิตเพียง $\approx 33.3\%$)
   * *ทางออก:* คั่นสิทธิ์ Read-only ด้วย `wollomatic/socket-proxy` และแยกเส้นทาง Backup เป็น **Logical Dump** สำหรับฐานข้อมูล (`pg_dump`, `mariadb-dump`, `mongodump`) คู่กับ **Restic Snapshot** สำหรับไฟล์และ Volumes

---

## 5. การศึกษาความเป็นไปได้ในการเชื่อมต่อรับช่วงต่อจาก Portainer.io เดิม

สำหรับองค์กรหรือผู้ใช้งานที่มีการติดตั้งและรัน **Portainer.io** อยู่เดิมบนเซิร์ฟเวอร์เดียวหรือหลายโหนด โครงการสามารถรองรับการบริหารจัดการต่อได้ผ่านโมดูล **Portainer Bridge & Adoption** โดยแบ่งรูปแบบการทำงานเป็น 2 ระยะ:

1. **ระยะเชื่อมต่อควบคุมร่วม (Co-existence / API Bridge Mode):**
   * Control Plane ของระบบใหม่เชื่อมต่อเข้า Portainer REST API เดิมผ่าน Access Token (`X-API-Key`) เพื่อดึงรายการ Environments (`/api/endpoints`), Stacks (`/api/stacks`) และส่งผ่านคำสั่งจัดการ Container/Image/Volume/Network ผ่าน Docker Proxy API (`/api/endpoints/{id}/docker/...`)
   * ผู้ใช้งานสามารถมองเห็นและสั่งการโฮสต์เดิมทั้งหมดจากหน้าจอใหม่ได้ตั้งแต่วันแรกโดยไม่ต้องรื้อถอนหรือติดตั้ง Agent ใหม่ทันที
2. **ระยะรับช่วงต่อเต็มรูปแบบ (Native File-First Adoption / Takeover Mode):**
   * ติดตั้ง Outbound Host Agent ลงบนโหนดเดิม (สามารถรันคู่ขนานกับ Portainer Agent ได้ทันทีเนื่องจากใช้งาน Docker Unix Socket ร่วมกัน)
   * ระบบจะดึงนิยาม Compose จาก Portainer API (`/api/stacks/{id}/file`) ผสานกับการตรวจสอบจริงจาก Docker Engine บนโฮสต์ เพื่อแปลงเป็นโครงสร้าง **File-First** (`/opt/stacks/...`) และปลดล็อกข้อจำกัด *Limited Control* ให้สามารถใช้ฟีเจอร์ Zero-Downtime Rolling Update, Cgroups v2 Metrics และ Restic Backup ได้ครบถ้วน

---

## 6. กลุ่มผู้ใช้งานเป้าหมายและคุณค่าที่ส่งมอบ (Target Personas & Value Proposition)

| กลุ่มผู้ใช้งาน (Persona) | ปัญหาหลักที่พบในปัจจุบัน | คุณค่าที่ได้รับจาก ComposeControl |
| :--- | :--- | :--- |
| **DevOps / SRE Engineer** | ต้องสลับใช้ Portainer ดู Container/Network และใช้ Dokploy/CI เพื่อ Deploy แอป เสียเวลาซิงก์สถานะ | จัดการทุกอย่างในหน้าจอเดียว แก้ไฟล์ YAML บนดิสก์หรือ CLI ได้ตรงโดยไม่พัง และทำ Zero-Downtime Rollout ได้ในคลิกเดียว |
| **Self-Hosted Enthusiast / Homelab** | ทรัพยากร VPS จำกัด (RAM $1\text{--}4\text{ GB}$) รัน Coolify/Dokploy แล้วกิน RAM หนัก | ใช้ Control Plane แบบ Go Static Binary ที่เบาเป็นพิเศษ พร้อมคลัง Template กว่า $1,200+$ แอป (Dokploy + Portainer JSON) |
| **Software Agency / Enterprise Team** | ดูแลหลายเซิร์ฟเวอร์ของลูกค้าหลัง NAT/Firewall และต้องการแยกสิทธิ์ตามโปรเจกต์/สภาพแวดล้อม | เชื่อมต่อโหนดลูกผ่าน Outbound mTLS โดยไม่ต้องเปิดพอร์ตขาเข้า พร้อม Casbin Domain RBAC และ Audit Logs ครบถ้วน |