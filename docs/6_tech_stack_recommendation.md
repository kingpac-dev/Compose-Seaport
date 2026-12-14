# ข้อเสนอแนะสแต็กเทคโนโลยีที่เหมาะสมที่สุด (Tech Stack Recommendation)
## แพลตฟอร์มจัดการ Docker Compose แบบ Web UI (ComposeControl)

**รหัสเอกสาร:** DOC-06-TECH-STACK  
**เวอร์ชัน:** 1.0

---

## 1. เกณฑ์การประเมินและคัดเลือกเทคโนโลยี (Evaluation Criteria)

การคัดเลือกเทคโนโลยีสำหรับ ComposeControl พิจารณาจาก 5 ปัจจัยหลักที่ส่งผลโดยตรงต่อต้นทุนการดูแลระบบ ความเสถียร และความเข้ากันได้ในระบบนิเวศ Docker ปี 2026:
1. **Resource Footprint (น้ำหนัก $25\%$):** Control Plane และ Agent ต้องใช้ RAM และ CPU ต่ำมากเพื่อให้รันบน Micro-VPS ได้โดยไม่แย่งทรัพยากรแอปพลิเคชัน
2. **Cloud-Native & Docker Ecosystem Alignment (น้ำหนัก $25\%$):** รองรับ Docker Engine v29, Compose v5 และ BuildKit ได้โดยตรงในภาษาแม่
3. **Single-Binary Distribution & Embedded UI (น้ำหนัก $20\%$):** ติดตั้งง่าย ไร้ Dependency ภายนอก (Zero Runtime Dependencies) และฝัง Web UI ลงในไบนารีเดียว
4. **Concurrency & Multiplexed Streaming (น้ำหนัก $15\%$):** รองรับการสตรีม Logs, Terminal PTY และ RPC นับพันช่องทางพร้อมกันได้อย่างเสถียร
5. **Security Primitives (น้ำหนัก $15\%$):** มีกลไกระดับ Standard Library สำหรับป้องกัน Path Traversal และจัดการการเข้ารหัส

---

## 2. การวิเคราะห์เปรียบเทียบและข้อเสนอแนะรายเลเยอร์

### 2.1 ภาษาหลักสำหรับ Control Plane และ Agent
* **ตัวเลือกที่แนะนำ:** **Go (เวอร์ชัน 1.24.3 ขึ้นไป)**
* **เปรียบเทียบทางเลือก:**
  * *Go 1.24.3+ (แนะนำสูงสุด):* เป็นภาษาแม่ของ Docker, Compose, Traefik, Caddy และ BuildKit คอมไพล์เป็น Static Binary เดียว (`CGO_ENABLED=0`) มีขนาดอิมเมจ Multi-stage เพียง $\approx 6.1\text{ MB}$ ใช้ Idle RAM ต่ำ ($\approx 45\text{--}95\text{ MB}$) และมี `os.OpenRoot` ใน Standard Library สำหรับป้องกัน Path Traversal ระดับ Kernel
  * *TypeScript / Node.js (เช่น Dokploy):* พัฒนา UI ร่วมกับ Backend ได้เร็วผ่าน tRPC แต่ใช้ Idle RAM สูง ($350\text{--}450\text{ MB}$) และไลบรารี `docker-modem` เคยเกิดปัญหาหยุดทำงานกับ Docker v29 เนื่องจาก Hardcode API Version
  * *Rust (เช่น Komodo):* ประสิทธิภาพและความปลอดภัยหน่วยความจำสูงสุด แต่ใช้เวลาคอมไพล์นานกว่า และขาด SDK ระดับสูงของ Docker Compose และ BuildKit ที่พัฒนาเป็นภาษา Go

### 2.2 Docker & Compose SDK Integration
* **ตัวเลือกที่แนะนำ:** **`github.com/moby/moby/client` v29** ร่วมกับ **Docker Compose v5 SDK (แยกเป็น Subprocess)**
* **เหตุผลทางวิศวกรรม:**
  * โมดูล `github.com/docker/docker` เดิมหยุดพัฒนาที่ v28.5.2 และย้ายไปอยู่ที่ `moby/moby/client` + `moby/moby/api` ซึ่งรองรับ Automatic API Version Negotiation กับ Docker Engine v29
  * เนื่องจาก Compose v5 SDK ยังบังคับอ้างอิง `docker/cli v28.5.2+incompatible` จึงแนะนำให้แยก `compose-runner` เป็น Helper Binary ใน `go.work` สื่อสารผ่าน JSON-RPC เพื่อป้องกัน Dependency Conflict และป้องกัน `os.Exit(1)` จาก Cobra CLI

### 2.3 ฐานข้อมูลหลักและระบบคิวงาน (Database & Queue)
* **ตัวเลือกที่แนะนำ:** **PostgreSQL 16+ (พร้อมไลบรารี `river`)** สำหรับ Production / Multi-Host และ **SQLite 3.45+ (WAL Mode)** สำหรับ Single-Node
* **เหตุผลทางวิศวกรรม:**
  * การตัด Redis ออกและใช้ PostgreSQL Transactional Job Queue (`SELECT ... FOR UPDATE SKIP LOCKED` + `LISTEN/NOTIFY`) ช่วยลดชิ้นส่วนโครงสร้างพื้นฐานที่ต้องดูแลลง $1$ ระบบเต็มๆ
  * ผูกการเปลี่ยนสถานะ Deployment กับการส่งคิวงานใน Atomic Transaction เดียวกัน ทำให้เมื่อ Worker ถูก OOM-Kill ระบบจะปล่อย Lock และกู้สถานะอัตโนมัติ (แก้ปัญหาคิวค้างแบบ In-Memory Queue)
  * การรองรับ SQLite WAL ในโหมดเริ่มต้นช่วยให้ผู้ใช้สามารถสั่งรันแพลตฟอร์มได้ทันทีโดยไม่ต้องติดตั้ง PostgreSQL แยก

### 2.4 Reverse Proxy และระบบออกใบรับรอง SSL/TLS
* **ตัวเลือกที่แนะนำ:** **สถาปัตยกรรม Pluggable Proxy รองรับทั้ง Caddy v2 (`v2.11.9+`) และ Traefik v3 (`v3.6.7+`)**
* **แนวทางการเลือกใช้งาน:**
  * **Caddy v2 (ค่าเริ่มต้นแนะนำสำหรับ Single-Node / Micro-VPS):** ไม่จำเป็นต้อง Mount Docker Socket เลยเพราะ Host Agent ยิง JSON เข้า Caddy Admin API (`127.0.0.1:2019/load`) โดยตรง รองรับ Zero-Downtime Atomic Reload และ HTTP/3 ในตัว
  * **Traefik v3 (แนะนำสำหรับ Swarm / Enterprise Routing):** รองรับ Docker Swarm Mode เต็มรูปแบบและมี Middleware ครบครัน (Retry, ForwardAuth, RateLimit) โดยต้องรันผ่าน `wollomatic/socket-proxy` (เปิด `-allowHEAD=/_ping`) และตั้งค่า `exposedbydefault=false`

### 2.5 Build Engine (การแปลงซอร์สโค้ดเป็น Container Image)
* **ตัวเลือกที่แนะนำ:** **Railpack (Version Pinned)** คู่กับ **BuildKit Daemon**
* **เหตุผลทางวิศวกรรม:**
  * แทนที่ Nixpacks (ที่ยุติการพัฒนาใน ต.ค. 2025) โดยใช้ Mise และ BuildKit LLB ช่วยลดขนาด Base Image ลงได้ $38\%$ สำหรับ Node.js และ $77\%$ สำหรับ Python รวมถึงรองรับ BuildKit Secrets โดยไม่ทิ้งร่องรอยความลับไว้ใน Image Layers

### 2.6 Frontend Web IDE และ Visual Topology
* **ตัวเลือกที่แนะนำ:** **React 19 + TypeScript 5.x** (ฝังใน Go Binary ผ่าน `//go:embed`)
* **ไลบรารีหลักที่แนะนำ:**
  * **YAML Editor:** `monaco-yaml` ผูกกับ `compose-spec.json` อย่างเป็นทางการ พร้อมแยก Model URI รายไฟล์เพื่อทำ Real-time Validation
  * **Web Terminal:** `@xterm/xterm` + `@xterm/addon-fit` + `@xterm/addon-web-links`
  * **Visual Topology:** `@xyflow/react` + `elkjs` สำหรับจัดวางแผนผัง Service/Network/Volume อัตโนมัติ (สามารถเรนเดอร์ $500\text{ โหนด}$ ได้ภายใน $64\text{ ms}$)
  * **Styling & State:** Tailwind CSS + TanStack Query (จัดการ Cache และ SSE Stream State)

### 2.7 Security, Authentication และ Backup Engine
* **Authorization:** **Casbin** (Domain-Scoped RBAC Model `org:project:env`) + **OIDC/SSO** (`coreos/go-oidc`)
* **Secrets Encryption:** **Envelope Encryption** (Master KEK $32\text{B}$ + Tenant DEK $32\text{B}$ + `AES-256-GCM`)
* **Backup & Storage:** Logical DB Dump (`pg_dump`, `mariadb-dump --single-transaction`, `mongodump`) คู่กับ **Restic + Rclone** สำหรับ Volume Snapshot ขึ้น S3 (พิสูจน์แล้วว่ากู้คืนได้ใน $17\text{ วินาที}$ และใช้พื้นที่เพียง $43\text{ MB}$ สำหรับ $3\text{ Snapshots}$)
* **Vulnerability Scanner:** **Trivy** (CLI / Server Mode) สำหรับสแกนอิมเมจและไฟล์ Compose ก่อน Deploy

---

## 3. รายการเวอร์ชันซอฟต์แวร์แนะนำสำหรับ Production (Bill of Materials)

| องค์ประกอบ (Component) | เทคโนโลยี / แพ็กเกจ | เวอร์ชันขั้นต่ำที่แนะนำ | หมายเหตุสำคัญ |
| :--- | :--- | :--- | :--- |
| **Go Compiler** | `golang` | `1.24.3+` | จำเป็นเพื่อปิดช่องโหว่ CVE-2025-22873 ใน `os.OpenRoot` |
| **Docker Engine** | `moby/moby` | `29.3.0+` | เปิด Automatic API Version Negotiation |
| **Docker Compose** | `docker/compose/v5` | `5.8.0+` | รันแยกใน Helper Subprocess `compose-runner` |
| **Database (Cluster)** | `PostgreSQL` + `riverqueue/river` | `PostgreSQL 16+` | ใช้ `SKIP LOCKED` + `LISTEN/NOTIFY` |
| **Database (Single)** | `SQLite` (`modernc.org/sqlite`) | `3.45.0+` | Pure Go ไม่ต้องใช้ CGO เปิด `PRAGMA journal_mode=WAL` |
| **Tunnel Multiplexer** | `hashicorp/yamux` + `google.golang.org/grpc` | `yamux v0.1.2+` | ใช้ร่วมกับ `mTLS` และใบรับรอง `Ed25519` |
| **Reverse Proxy** | `Caddy` / `Traefik` | `Caddy v2.11.9+` / `Traefik v3.6.7+` | ปิดพอร์ต Admin API ของ Caddy ไว้เฉพาะ Loopback |
| **Socket Proxy** | `wollomatic/socket-proxy` | `Latest Stable` | ใช้คั่นสิทธิ์ Read-only เมื่อเปิดใช้ Traefik |
| **Build Engine** | `railwayapp/railpack` + `moby/buildkit` | `Pinned Release` | ตั้งค่า BuildKit GC เผื่อพื้นที่ว่าง $\ge 10\text{ GB}$ |
| **Backup Engine** | `restic` + `rclone` | `Restic 0.17+` | รันควบคู่ Logical Dump สำหรับฐานข้อมูล |