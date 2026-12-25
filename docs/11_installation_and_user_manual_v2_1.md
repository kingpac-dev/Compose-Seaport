# คู่มือการติดตั้ง ตั้งค่า และใช้งานฉบับสมบูรณ์ — Compose Seaport v2.1

**รหัสเอกสาร:** DOC-11-INSTALL-USER-MANUAL-V2.1  
**เวอร์ชันซอฟต์แวร์:** Compose Seaport v2.1 (Go `1.26+` Embedded Web IDE + React 19 + TypeScript + Tailwind 4)  
**ระบบปฏิบัติการเป้าหมาย:** Ubuntu 26.04 LTS (`amd64` / `arm64`), Linux `systemd`, Windows (`amd64`) และ Multi-Host 3-Zone Cluster  

![Compose Seaport Hero Banner](assets/01-hero-banner.jpg)

> [!TIP]
> เอกสารฉบับนี้รวบรวมขั้นตอนการเตรียมเครื่อง การติดตั้งครบทั้ง 4 รูปแบบ การตั้งค่าความปลอดภัยระดับ Production การเปลี่ยน Public URL / Domain คู่มือการใช้งานครบทั้ง 12 หน้าจอ คีย์ลัด Keyboard-First และการดูแลรักษา Day-2 สำหรับเวอร์ชัน **v2.1** ไว้ในเล่มเดียว (ดูเพิ่มเติมเฉพาะทางบน Ubuntu 26.04 LTS ได้ใน [10_ubuntu_26_04_installation_and_user_guide.md](10_ubuntu_26_04_installation_and_user_guide.md))

---

## สารบัญ

1. [บทที่ 1: ภาพรวมระบบ สถาปัตยกรรม 3 โซน และสมรรถนะ v2.1](#บทที่-1-ภาพรวมระบบ-สถาปัตยกรรม-3-โซน-และสมรรถนะ-v21)
2. [บทที่ 2: การเตรียมสภาพแวดล้อมเครื่องเซิร์ฟเวอร์ (Prerequisites)](#บทที่-2-การเตรียมสภาพแวดล้อมเครื่องเซิร์ฟเวอร์-prerequisites)
3. [บทที่ 3: คู่มือการติดตั้งครบทั้ง 4 รูปแบบ (Installation Matrix)](#บทที่-3-คู่มือการติดตั้งครบทั้ง-4-รูปแบบ-installation-matrix)
4. [บทที่ 4: คู่มือการตั้งค่าระบบ ความปลอดภัย และ Envelope Vault](#บทที่-4-คู่มือการตั้งค่าระบบ-ความปลอดภัย-และ-envelope-vault)
5. [บทที่ 5: คู่มือการใช้งานครบทุกเมนู 12 หน้าจอ และคีย์ลัด Keyboard-First](#บทที่-5-คู่มือการใช้งานครบทุกเมนู-12-หน้าจอ-และคีย์ลัด-keyboard-first)
6. [บทที่ 6: การดูแลรักษา การอัปเกรด และการแก้ไขปัญหา (Operations Runbook)](#บทที่-6-การดูแลรักษา-การอัปเกรด-และการแก้ไขปัญหา-operations-runbook)

---

## บทที่ 1: ภาพรวมระบบ สถาปัตยกรรม 3 โซน และสมรรถนะ v2.1

**Compose Seaport v2.1** เป็นแพลตฟอร์มควบคุม **Docker Compose (File-First)**, **Kubernetes / K3s** และ **Self-Hosted PaaS** ที่คอมไพล์เป็น **Single Static Binary** ในภาษา Go พร้อมฝังหน้าเว็บ React 19 Web IDE ไว้ภายใน ไม่มี Redis ไม่มี Runtime ภายนอก และใช้ไฟล์ `compose.yaml` + `.env` บนดิสก์ (`/opt/stacks/<project>/<stack>/`) เป็นแหล่งความจริงหลัก (Single Source of Truth)

![3-Zone Hybrid Control Plane Topology](assets/02-3zone-architecture.jpg)
![File-First Single Source of Truth](assets/03-file-first-workflow.jpg)

### 1.1 สถาปัตยกรรมเพิ่มสมรรถนะในเวอร์ชัน v2.1 (Full-Stack Performance Engine)

![Compose Seaport v2.1 Full-Stack Performance Architecture](assets/16-v21-performance-architecture.jpg)

1. **Database & Queue Tier:**
   - เพิ่ม **12 Secondary Indexes** (`008_v21_performance_indexes.sql`) บนตาราง `audit_logs`, `deployments`, `stacks`, `role_bindings`, `backup_runs`, `job_queue_leases`, `proxy_routes`, `git_sources`, `backup_configs`, `endpoints`, และ `endpoint_access`
   - ปรับแต่ง SQLite WAL (`PRAGMA temp_store=MEMORY;`, `PRAGMA cache_size=-16000;`, `SetMaxOpenConns(1)`) และจัดลำดับคิวด้วย `ORDER BY j.created_at ASC, j.id ASC` ร่วมกับ RFC 9562 UUIDv7 เพื่อให้การทำงาน FIFO แม่นยำทุกเสี้ยววินาทีโดยไม่ต้องใช้ Redis
2. **API & Concurrency Tier:**
   - **HTTP Gzip Pool (`gzip.BestSpeed`):** บีบอัดการตอบกลับ JSON อัตโนมัติ และบายพาสอัตโนมัติสำหรับ WebSocket Upgrade, `text/event-stream`, `/logs` และ `/terminal`
   - **Cache-Control:** ตั้ง `public, max-age=31536000, immutable` บนไฟล์ `/assets/*` ที่แฮชชื่อ และ `no-cache` สำหรับ HTML หลัก
   - **O(1) RBAC User-Org Index & Bounded 6-Worker Pools:** ตรวจสอบสิทธิ์องค์กรแบบ lock-free read (`HasAnyOrgRole`) พร้อม `POST /api/v1/endpoints/ping-all` และ Fleet Drift Scan แบบ 6 workers ขนาน
3. **Frontend Bundle & Sub-Second UX Tier:**
   - แยกโหลดทุกหน้าจอด้วย `React.lazy` พร้อม Hover/Focus Prefetch และแยก CSS ของ `@xyflow/react` กับ `@xterm/xterm` ออกเป็น lazy chunks ทำให้ Initial Entry JS ใน production build เหลือ **`323.65 kB`** (`99.13 kB` gzip) และ CSS หลักเหลือ **`71.01 kB`** (`11.03 kB` gzip)
   - เพิ่ม Skeleton Loaders, `250ms` Debounced Search, Non-thrashing Monaco IDE (ไม่ทำลาย/สร้าง Editor ใหม่เมื่อสลับ `readOnly`), `ToastProvider` และ `ConfirmDialog` แทนที่ `window.confirm()` 100%

### 1.2 สเปกเครื่องขั้นต่ำและตารางพอร์ตเครือข่าย (Firewall Matrix)

| บทบาท / โซน | CPU ขั้นต่ำ / แนะนำ | RAM ขั้นต่ำ / แนะนำ | พื้นที่ SSD | พอร์ตขาเข้า (Inbound) |
| :--- | :--- | :--- | :--- | :--- |
| **Single-Node All-in-One** | 1 vCPU / 2+ vCPU | 1 GB / 2–4 GB | 20 GB+ | `80/tcp`, `443/tcp`, `8080/tcp`, `8443/tcp` |
| **Zone 1: Control Plane** | 1 vCPU / 2+ vCPU | 1 GB / 2 GB | 20 GB+ | `8080/tcp` (หรือ `443` ผ่าน Proxy), `8443/tcp` (`mTLS + yamux`) |
| **Zone 2: Managed Runtime Node** | ตามเวิร์กโหลด | ตามเวิร์กโหลด | 40 GB+ | **ไม่ต้องเปิดพอร์ตจัดการขาเข้า** (`80/443` เฉพาะเว็บแอปผู้ใช้) |
| **Zone 3: Dedicated Build Server** | 2 vCPU / 4+ vCPU | 4 GB / 8 GB | 50 GB+ | **ไม่ต้องเปิดพอร์ตขาเข้า** (Dial Outbound สู่ Zone 1 `:8443`) |

---

## บทที่ 2: การเตรียมสภาพแวดล้อมเครื่องเซิร์ฟเวอร์ (Prerequisites)

### 2.1 ตรวจสอบระบบและติดตั้งเครื่องมือพื้นฐานบน Ubuntu 26.04 LTS

```bash
sudo apt-get update && sudo apt-get upgrade -y
sudo apt-get install -y ca-certificates curl gnupg openssl ufw restic rclone git

# ตรวจสอบ Unified Cgroups v2 (จำเป็นสำหรับการวัด RAM จริงและ CFS CPU Throttling)
cat /sys/fs/cgroup/cgroup.controllers
```

### 2.2 ติดตั้ง Docker Engine v29+ และ Docker Compose Plugin

```bash
sudo install -m 0755 -d /etc/apt/keyrings
sudo curl -fsSL https://download.docker.com/linux/ubuntu/gpg -o /etc/apt/keyrings/docker.asc
sudo chmod a+r /etc/apt/keyrings/docker.asc

echo \
  "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/ubuntu \
  $(. /etc/os-release && echo "${VERSION_CODENAME}") stable" | \
  sudo tee /etc/apt/sources.list.d/docker.list > /dev/null

sudo apt-get update
sudo apt-get install -y docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
sudo systemctl enable --now docker
docker version && docker compose version
```

### 2.3 ป้องกันดิสก์เต็มด้วย `/etc/docker/daemon.json` และตั้งค่า UFW

```bash
sudo tee /etc/docker/daemon.json >/dev/null <<'EOF'
{
  "log-driver": "local",
  "log-opts": {
    "max-size": "20m",
    "max-file": "5"
  },
  "live-restore": true
}
EOF
sudo systemctl restart docker

# เตรียมโฟลเดอร์ File-First และข้อมูลระบบ
sudo mkdir -p /opt/stacks /var/lib/seaport
sudo chmod 750 /opt/stacks /var/lib/seaport

# ตั้งค่า Firewall (UFW)
sudo ufw allow OpenSSH
sudo ufw allow 80/tcp
sudo ufw allow 443/tcp
sudo ufw allow 8080/tcp
sudo ufw allow 8443/tcp
sudo ufw --force enable
```

> [!WARNING]
> หากวางแผนเปิดใช้งาน **Docker Swarm Mode** บนโหนดนั้น ต้องลบ `"live-restore": true` ออกจาก `/etc/docker/daemon.json` ก่อน เนื่องจาก Docker Swarm ไม่รองรับโหมด `live-restore`

---

## บทที่ 3: คู่มือการติดตั้งครบทั้ง 4 รูปแบบ (Installation Matrix)

![Compose Seaport v2.1 Deployment Topologies and Install Matrix](assets/19-deployment-topologies-and-install-matrix.jpg)

### 3.1 รูปแบบที่ 1: ติดตั้งอัตโนมัติบน Ubuntu 26.04 LTS ด้วยสคริปต์เดียว

สคริปต์ [install-ubuntu-26.04.sh](file:///d:/GitHub/Compose-Seaport/scripts/install-ubuntu-26.04.sh) จะตรวจเช็ก Cgroups v2, ติดตั้งแพ็กเกจ + Docker Engine, ตั้งค่า `/etc/docker/daemon.json`, สร้างโฟลเดอร์ `/opt/stacks` และตั้ง UFW ให้โดยอัตโนมัติ:

```bash
# 1) ติดตั้งโหมดเครื่องเดียว (Single-Node + SQLite WAL + Caddy v2)
sudo bash scripts/install-ubuntu-26.04.sh \
  --mode single-node \
  --public-url https://seaport.kingpac-th.com \
  --configure-ufw

# 2) หรือติดตั้งโหมด Control Plane สำหรับคลัสเตอร์หลายเครื่อง (PostgreSQL 16 + River Queue)
sudo bash scripts/install-ubuntu-26.04.sh \
  --mode cluster-control-plane \
  --public-url https://seaport.kingpac-th.com \
  --configure-ufw
```

### 3.2 รูปแบบที่ 2: ติดตั้งแบบ Single-Node All-in-One ด้วย Docker Compose

ใช้ไฟล์ [deploy/single-node/compose.yaml](file:///d:/GitHub/Compose-Seaport/deploy/single-node/compose.yaml) และ [deploy/single-node/.env.example](file:///d:/GitHub/Compose-Seaport/deploy/single-node/.env.example) ซึ่งรัน Control Plane คู่กับ sidecar **Caddy v2** (`network_mode: "service:seaport"`, ยึด Admin API ไว้เฉพาะ `127.0.0.1:2019` โดยไม่แตะ Docker socket):

```bash
cd deploy/single-node
cp .env.example .env

# สร้างคีย์เข้ารหัส Envelope Vault (32-byte Hex) และ JWT Secret
sed -i "s|SEAPORT_MASTER_KEK=.*|SEAPORT_MASTER_KEK=$(openssl rand -hex 32)|" .env
sed -i "s|SEAPORT_JWT_SECRET=.*|SEAPORT_JWT_SECRET=$(openssl rand -base64 32)|" .env
sed -i "s|SEAPORT_PUBLIC_URL=.*|SEAPORT_PUBLIC_URL=https://seaport.example.com|" .env

docker compose up -d --build
```

#### วิธีเปลี่ยน Public URL / โดเมน (เช่นเปลี่ยนจาก `https://seaport.example.com` เป็น `https://seaport.kingpac-th.com`)
1. แก้ไขค่า `SEAPORT_PUBLIC_URL=https://seaport.kingpac-th.com` ใน `deploy/single-node/.env` (หรือ `deploy/production-cluster/.env` / `/etc/seaport/seaport.env`)
2. ชี้ DNS A Record ของโดเมนใหม่มายัง Public IP ของเซิร์ฟเวอร์ Control Plane และเปิดพอร์ต `80/443/8443` ให้ถูกต้อง
3. สั่งรัน `docker compose up -d` (หรือ `sudo systemctl restart seaport`) เพื่อให้ระบบสร้างคำสั่งติดตั้ง Agent (`install.sh`), OIDC Redirect URL และลิงก์ GitOps Webhook ด้วยโดเมนใหม่ทันที

### 3.3 รูปแบบที่ 3: ติดตั้งแบบ Multi-Host 3-Zone Production Cluster

1. **Zone 1 (Control Plane + PostgreSQL 16 + River Queue):**
   ```bash
   cd deploy/production-cluster
   cp .env.example .env
   # แก้ไข POSTGRES_PASSWORD, SEAPORT_MASTER_KEK, SEAPORT_JWT_SECRET และ SEAPORT_PUBLIC_URL ให้เรียบร้อย
   docker compose -f compose.control-plane.yaml up -d --build
   ```
2. **Zone 2 (Managed Runtime Node หลัง NAT/Firewall):**
   - เข้าหน้าเว็บ **Nodes & Backups → Add Outbound Node** หรือ **Environments (`/endpoints`) → Quick Setup Wizard → Seaport Agent (mTLS)** เพื่อสร้าง `Join Token` แบบใช้ครั้งเดียว (`spt_...`)
   - รันบนเครื่อง Runtime Node ปลายทางด้วย [install-agent.sh](file:///d:/GitHub/Compose-Seaport/scripts/install-agent.sh):
     ```bash
     SEAPORT_CONTROL_URL=https://seaport.kingpac-th.com \
     SEAPORT_TUNNEL_ADDR=seaport.kingpac-th.com:8443 \
     SEAPORT_JOIN_TOKEN=spt_... \
     ./scripts/install-agent.sh

     docker compose --env-file /var/lib/seaport-agent/agent.env \
       -f deploy/production-cluster/compose.runtime-node.yaml up -d
     ```
3. **Zone 3 (Dedicated Build Server — Docker Buildx / Railpack + Trivy):**
   ```bash
   docker compose -f deploy/production-cluster/compose.build-node.yaml up -d --build
   ```

### 3.4 รูปแบบที่ 4: Bare-Metal Static Binaries + `systemd` (Linux & Windows)

เมื่อ build จากซอร์สด้วย [build.ps1](file:///d:/GitHub/Compose-Seaport/scripts/build.ps1) จะได้ไบนารีแบบ Static ทั้ง **15 ไฟล์** ในโฟลเดอร์ `dist/` สำหรับ `linux/amd64`, `linux/arm64` และ `windows/amd64` (`seaport`, `seaport-agent`, `seaport-builder`, `seaport-upgrader`, `seaport-compose`):

```bash
# ตัวอย่างการติดตั้งบน Ubuntu/Debian Bare-Metal (linux/amd64)
sudo install -m 0755 dist/seaport-linux-amd64 /usr/local/bin/seaport
sudo install -m 0755 dist/seaport-compose-linux-amd64 /usr/local/bin/seaport-compose
sudo install -m 0755 dist/seaport-upgrader-linux-amd64 /usr/local/bin/seaport-upgrader

sudo mkdir -p /etc/seaport /var/lib/seaport /opt/stacks
sudo cp deploy/single-node/.env.example /etc/seaport/seaport.env
# แก้ไข /etc/seaport/seaport.env (ตั้งค่า SEAPORT_ENV=production, KEK, JWT, PUBLIC_URL)

sudo cp deploy/systemd/seaport.service /etc/systemd/system/seaport.service
sudo systemctl daemon-reload
sudo systemctl enable --now seaport
```

> สำหรับเครื่อง Runtime Node แบบ Bare-Metal ให้ติดตั้ง `seaport-agent-linux-<arch>` คู่กับ [deploy/systemd/seaport-agent.service](file:///d:/GitHub/Compose-Seaport/deploy/systemd/seaport-agent.service) และไฟล์ `/var/lib/seaport-agent/agent.env`

---

## บทที่ 4: คู่มือการตั้งค่าระบบ ความปลอดภัย และ Envelope Vault

![4-Layer Defense-in-Depth & Envelope Vault](assets/05-security-defense-in-depth.jpg)
![Security & Compliance Posture Scorecard + Envelope Vault Key Hierarchy](assets/11-security-posture-and-envelope-vault.jpg)

### 4.1 ตารางตัวแปรสภาพแวดล้อมหลัก (`SEAPORT_*`)

| ตัวแปร | ค่าเริ่มต้น | ระดับความสำคัญ | คำอธิบาย |
| :--- | :--- | :--- | :--- |
| `SEAPORT_ENV` | `development` | **บังคับ `production`** | บังคับตรวจสอบ `SEAPORT_MASTER_KEK` และการตั้งค่าความปลอดภัย |
| `SEAPORT_MASTER_KEK` | *(สร้างชั่วคราวใน dev)* | **บังคับ (32 Bytes)** | Master Key สำหรับ Envelope Vault (`KEK → DEK → Secret`) **ห้ามทำหาย** |
| `SEAPORT_JWT_SECRET` | *(สุ่มเมื่อบูต)* | **แนะนำกำหนดตายตัว** | คีย์ลงนาม JWT Session เพื่อไม่ให้ Session หลุดเมื่อรีสตาร์ท |
| `SEAPORT_DB_DRIVER` | `sqlite` | เลือกได้ | `sqlite` (WAL + 16MB cache) หรือ `postgres` (PG 16+ พร้อม River) |
| `SEAPORT_DB_DSN` | `./data/seaport.db` | บังคับเมื่อใช้ `postgres` | พาธไฟล์ SQLite หรือ PostgreSQL DSN |
| `SEAPORT_DATA_DIR` | `./data` | ระบุ | ที่เก็บ PKI (`ca.crt`, `ca.key`) และฐานข้อมูล |
| `SEAPORT_STACKS_DIR` | `/opt/stacks` | ระบุ | Root Directory ของ File-First Stack (`os.OpenRoot` confinement) |
| `SEAPORT_HTTP_ADDR` | `:8080` | ระบุ | พอร์ต HTTP API / Web IDE / SSE / WebSocket / Webhooks |
| `SEAPORT_TUNNEL_ADDR` | `:8443` | ระบุ | พอร์ตรับ Outbound `mTLS + yamux` จาก Agent |
| `SEAPORT_PUBLIC_URL` | `http://localhost:8080` | **ตั้งตรงโดเมนจริง** | URL สาธารณะสำหรับ OIDC Redirect, Webhook และ Agent Installer |
| `SEAPORT_DEFAULT_PROXY` | `caddy` | เลือกได้ | `caddy` (Loopback `:2019`) หรือ `traefik` |
| `SEAPORT_ALLOW_PRIVATE_URLS` | `false` | `true` เมื่อเชื่อม LAN | อนุญาตเชื่อมต่อ Portainer/Webhook ในเครือข่ายส่วนตัว (`10.x`, `172.x`, `192.168.x`) |
| `SEAPORT_ADMIN_EMAIL` / `PASSWORD` | *(ว่าง)* | ตัวเลือก Headless | สร้าง Superadmin อัตโนมัติโดยไม่ต้องผ่านหน้า Wizard |

### 4.2 กลไกความปลอดภัย 4 ชั้น (4-Layer Defense-in-Depth)
1. **Kernel Path Confinement (`os.OpenRoot`):** ป้องกัน CWE-22 Path Traversal และ Symlink escape ระดับเคอร์เนล
2. **Strict Allowlist & Zero Shell Execution (`zero sh -c`):** บังคับชื่อ Stack/Project ตาม `^[a-z0-9][a-z0-9_-]{0,62}$` อนุญาตเฉพาะไฟล์ `compose.yaml`/`compose.yml`/`docker-compose.yaml`/`docker-compose.yml`/`.env` และไม่เรียก `sh -c` เด็ดขาด (ตรวจจับด้วย Go AST Security Test)
3. **SSRF Guard & Bind-Mount Denylist:** บล็อกการ mount `/`, `/etc`, `/var/run/docker.sock` จากผู้ใช้ทั่วไป และกรอง URL ขาออกของ Webhook/Portainer
4. **Envelope Vault + DEK Rotation + Log Secret Redaction:** เข้ารหัสความลับด้วย AES-256-GCM แบบแยก DEK ตามองค์กร รองรับ **Rotate DEK** ทันที และเซ็นเซอร์ค่า Secret ทุกชนิดใน SSE Log, Audit Log, IaC Export, Sanitized Org Snapshot รวมถึงซ่อน Token ท้าย URL ของ Webhook Alerts ใน DOM (`maskWebhookURL`)

---

## บทที่ 5: คู่มือการใช้งานครบทุกเมนู 12 หน้าจอ และคีย์ลัด Keyboard-First

### 5.1 คีย์ลัด Keyboard-First และ Command Palette (`Ctrl+K`)

![Split-Screen Auth UX & Ctrl+K Command Palette](assets/15-split-screen-auth-and-command-palette.jpg)
![Keyboard-First UX & 5-Tab Governance Console](assets/18-keyboard-first-ux-and-governance-console.jpg)

| คีย์ลัด | การทำงาน | หมายเหตุ |
| :--- | :--- | :--- |
| **`Ctrl/Cmd + K`** | เปิด / ปิด **Command Palette** | ค้นหา Quick Actions, หน้าทั้งหมด (`G + X`), Environments และ Stacks |
| **`/`** | โฟกัสช่องค้นหาหลักของหน้านั้น (`[data-seaport-search]`) | ทำงานอัตโนมัติเมื่อไม่ได้พิมพ์อยู่ในช่อง input หรือ Monaco/xterm |
| **`?`** | เปิดหน้าต่างสรุปคีย์ลัด (**Keyboard Shortcuts Modal**) | กดปุ่ม `?` ที่มุมขวาบนของ Top Bar ได้เช่นกัน |
| **`G` แล้วตามด้วยอักษร** | กระโดดไปหน้านั้นภายใน 1.5 วินาที | `D` Dashboard, `A` Architecture, `S` Stacks, `R` Resources, `E` Endpoints, `P` Projects, `N` Nodes, `G` Registries, `B` Portainer Bridge, `T` Templates, `,` Settings |
| **`Ctrl/Cmd + S`** | บันทึกไฟล์ `compose.yaml` & `.env` ทันที | ใช้งานได้ใน **Stacks Web IDE** แม้โฟกัสอยู่ใน Monaco Editor |
| **`Esc`** | ปิด Modal, Command Palette, Sticky Inspector หรือ Backdrop | ปิดหน้าต่างซ้อนทับได้ทันทีในทุกหน้า |

---

### 5.2 Setup Wizard & Login + การสลับภาษา (EN / TH)
- เปิดเบราว์เซอร์ไปยัง `http://<server-ip>:8080` หรือ `https://<SEAPORT_PUBLIC_URL>`
- กรอกข้อมูลองค์กร, โปรเจกต์, Environment แรก และบัญชี Superadmin ในหน้า Split-Screen **Setup Wizard**
- สามารถสลับภาษา **EN / ไทย (TH)** ได้ทันทีจากปุ่มมุมล่างซ้าย หรือผ่าน Quick Action ใน **`Ctrl+K`**

### 5.3 Dashboard (Control Plane Overview)
- แสดง **Clickable KPI Cards** (กดเพื่อข้ามไปยัง Stacks, Resources, Nodes, Projects, Endpoints ได้ทันที) พร้อม **Skeleton Loaders** ระหว่างโหลด
- กด **Ping All** เพื่อตรวจสถานะทุก Environment พร้อมกันแบบขนาน (`POST /api/v1/endpoints/ping-all`)
- **CLI & Disk Stack Discovery:** กด **Scan Host** เพื่อค้นหา Stack เดิมบนโฮสต์หรือ Portainer จาก Label `com.docker.compose.project` แล้วกด **Adopt All** หรือ **Adopt** ทีละรายการเข้าสู่ `/opt/stacks` โดย **ไม่หยุด Container เดิม**
- **File-First Fleet Drift Health:** กด **Scan Fleet Drift** เพื่อตรวจสอบความแตกต่างของไฟล์บนดิสก์กับ Revision ล่าสุดแบบขนาน

### 5.4 Interactive System Architecture Console (`/architecture`)
![System Design & Live Architecture Console (/architecture)](assets/10-system-design-architecture-console.jpg)
- แสดงผังสด **3-Zone Hybrid Topology** และ 3 Lifecycle สำคัญ (`Zero-Downtime Rollout 4-Step`, `Outbound mTLS Tunnel`, `Envelope Vault KEK → DEK`) พร้อมกรอบสรุป **10 หลักการ System Design** ที่เชื่อมกับสถานะจริงของระบบ

### 5.5 Stacks & Compose Web IDE (`/stacks`)
![Stacks Web IDE v2.1 & Sticky Container Inspector](assets/17-stacks-ide-and-container-inspector.jpg)
![4-Step Non-Swarm Zero-Downtime Rolling Update](assets/04-zero-downtime-rollout.jpg)
![File-First Disk Drift Detection & Portable Stack Bundles](assets/12-file-first-drift-and-portable-bundles.jpg)

1. **แถบซ้ายอัจฉริยะ:** ค้นหา Stack (`/`), กรองสถานะ `All | Running | Stopped`, เรียงตาม `Name | Status | Updated`, เลือกหลายรายการเพื่อสั่ง **Bulk Actions** (`Pull`, `Restart`, `Rollout`, `Up`, `Down` พร้อมหน้าต่างยืนยันความปลอดภัย) และแจ้งเตือนหากกำลังเปลี่ยน Stack โดยมียอดแก้ไขค้างอยู่ (**`Unsaved`**)
2. **Toolbar แบ่ง 3 กลุ่ม:**
   - **Authoring:** `Save (Ctrl+S)`, `Resolved Preview` และเมนู **Tools ▾** (`Security Lint`, `Smart Diagnose` รองรับ AI Redacted, `Promote / Clone` ข้าม Env/Node, `Export Portable Bundle .json`, `Check Disk Drift` + Sync เข้า Revision)
   - **Lifecycle:** `Pull`, `Restart`, `Rollout`, `Up`, `Down`
     - **Rollout** เปลี่ยน container ที่อยู่หลัง Reverse Proxy โดยไม่ตัดทราฟฟิก: Pull image → เริ่ม container ใหม่คู่กับตัวเดิม → รอจนตัวใหม่พร้อม (Docker `healthcheck` ถ้ามี, ต่อพอร์ตได้ และตอบ Health Path ของ Route ถ้าตั้งไว้) → สลับ Route ไปตัวใหม่ → รอ 15 วินาทีให้คำขอค้างเสร็จแล้วจึงลบตัวเดิม จากนั้นจึงปรับ service อื่นให้ตรงกับไฟล์ Compose
     - **เงื่อนไข:** Stack ต้องมี Proxy Route (หน้า **Projects & PaaS → Reverse Proxy**) ที่ Upstream ชี้ไปยัง container ของ Stack นั้น, service หลัง Route ต้องรันอยู่ 1 container และต้องไม่กำหนด `container_name` หรือ host port ตายตัว หากไม่ครบ Rollout จะหยุดพร้อมบอกเหตุผล **ก่อนแตะ container ใด ๆ** ให้ใช้ `Pull` แล้ว `Up` แทน (มีช่วงหยุดสั้น ๆ)
     - หาก container ใหม่ไม่พร้อมภายใน 2 นาที ระบบจะลบตัวใหม่ทิ้ง (พร้อมเก็บ log ท้ายของมันไว้ในประวัติ Deployment) และตัวเดิมให้บริการต่อ งาน Rollout ที่ล้มเหลวจะไม่ถูกรันซ้ำอัตโนมัติ
     - โหนดระยะไกลต้องใช้ `seaport-agent` รุ่นเดียวกับ Control Plane
   - **Destructive:** ปุ่มลบ Stack พร้อม Confirm Dialog
3. **โหมดหน้าจอ IDE:** สลับระหว่าง **Split (`.yaml` + `.env`) | `compose.yaml` | `.env`** พร้อมแก้ปัญหา Monaco Thrash เมื่อเปลี่ยนสถานะ `readOnly`
4. **แท็บย่อยใน IDE:**
   - **Resolved Preview:** แสดง YAML หลัง Interpolate, ลำดับความสำคัญตัวแปร (Env Precedence) และคำเตือน Pre-Flight
   - **Service Topology:** ผังเชื่อมโยง Network/Volume/Service ที่คำนวณด้วย ELK (มีปุ่ม **Resolve & Render Topology** หากยังไม่ได้ประมวลผล)
   - **Live SSE Logs:** ใช้ [VirtualizedLogViewer.tsx](file:///d:/GitHub/Compose-Seaport/web/src/components/VirtualizedLogViewer.tsx) กรอง `all | stdout | stderr | system`, ค้นหา, กด **Copy** หรือดาวน์โหลด `.log`
   - **Deployments & Builds:** สั่ง Build Image ด้วย Dockerfile (`buildx`), Railpack หรือ Compose บน Zone 3 พร้อม Trivy/Grype Scan
   - **Revisions & Diff:** ดูประวัติ Git-style Diff และกู้คืน Revision เดิมลงดิสก์

#### 5.5.1 สร้าง Stack ใหม่ (Create Stack) — 4 Build Methods (v2.2)

กด **New Stack** แล้วระบุชื่อ, โหนดปลายทาง และเลือกว่าจะ **Deploy ทันที** หรือบันทึกไว้ก่อน จากนั้นเลือกวิธีสร้าง:

| Build method | การใช้งาน |
|---|---|
| **Web editor** | เขียนหรือวาง `compose.yaml` ใน Monaco IDE มีตัวอย่างเริ่มต้นให้เลือก |
| **Upload** | เลือกหรือลากไฟล์ `.yml` / `.yaml` (ไม่เกิน 4 MiB) และแก้ไขได้ก่อนสร้าง |
| **Repository** | ดึงไฟล์จาก Git ผ่าน `http(s)` ระบุ Reference (`refs/heads/...`, `refs/tags/...`), Compose path และ Additional paths ได้ |
| **Custom template** | เลือก Blueprint ขององค์กรหรือเทมเพลตในตัว กรอกตัวแปรและดูตัวอย่างก่อนสร้าง |

- **Environment variables:** กรอกทีละรายการ (โหมดง่าย), แก้เป็นข้อความ (โหมดขั้นสูง) หรือโหลดจากไฟล์ `.env`
- **Repository:**
  - Personal Access Token และ Webhook secret จัดเก็บแบบเข้ารหัสด้วย Envelope Vault ห้ามใส่รหัสผ่านใน URL
  - ใช้ URL ปลายทางจริง (มักลงท้ายด้วย `.git`) เพราะระบบไม่ตาม HTTP redirect เพื่อป้องกัน SSRF และ Token รั่วไหล
  - Additional paths รวมกับไฟล์หลักตามกฎของ `docker compose -f a -f b` เช่น `ports` ต่อท้าย, `environment` รวมตามชื่อตัวแปร, `command` ถูกแทนที่
  - ระบบดึงเฉพาะไฟล์ Compose และ `stack.env` / `.env` ไม่ดึงไฟล์อื่นใน repository ดังนั้น Compose ที่ใช้ `build:` หรือ bind mount ไฟล์ใน repo (เช่น `./nginx.conf`) ต้องเปลี่ยนไปใช้ image ที่ build แล้ว หรือวางไฟล์ไว้บนโหนดเอง
  - Git Sync ไม่อนุญาต Compose ที่ใช้ `privileged` หรือสิทธิ์ระดับโฮสต์ แม้ Stack นั้นสร้างโดย superadmin
- **GitOps updates:** เมื่อเปิดใช้และตั้ง Webhook secret แล้ว ให้คัดลอก Webhook URL จาก **Projects & PaaS → GitOps & Job Queue** ไปตั้งค่าใน GitHub/GitLab ทุก push ที่แก้ไฟล์ Compose หรือ `.env` ของ Stack จะ Deploy ใหม่ หากไม่เปิดใช้จะอัปเดตได้ด้วยปุ่ม **Sync** เท่านั้น
- **ค่า `.env` ตอน Sync:** ค่าที่มาจาก repository จะอัปเดตตาม repository ส่วนค่าที่แก้ใน Compose Seaport จะคงไว้
- **Pull request previews (ปิดไว้เป็นค่าเริ่มต้น):** เปิดได้ที่ **Projects & PaaS → GitOps & Job Queue** ต่อ Git source
  - แต่ละ Pull Request (GitHub) / Merge Request (GitLab) ที่ branch อยู่ใน repository เดียวกันและขอ merge เข้า branch ที่ Stack ติดตาม จะถูก Deploy เป็น **Stack แยก** ชื่อ `<stack>-pr-<เลข PR>` มีโฟลเดอร์, Compose project, volume และ network ของตัวเอง **Stack หลักไม่ถูกแตะ** ทั้งตอนเปิด, อัปเดต และปิด PR
  - เมื่อปิดหรือ merge PR ระบบจะลบ preview ทั้งชุด (container, network, volume และไฟล์) ลบ Stack หลักหรือ Git source ก็จะลบ preview ของมันด้วย
  - ระบบปรับไฟล์ Compose ของ preview อัตโนมัติและบันทึกสิ่งที่ปรับไว้ใน log: host port ตายตัวกลายเป็นพอร์ตสุ่ม (ดูพอร์ตจริงได้ใน log ของ Deployment), ตัด `container_name` / `labels` / IP ตายตัว / `build`, volume และ network ทุกตัวกลายเป็นของ preview เอง
  - Compose ที่อ้างสิ่งนอก preview จะถูกปฏิเสธ เช่น bind mount แบบ absolute path, `network_mode: host`, `privileged`, `devices`, `include`, `extends` ข้ามไฟล์, `env_file` นอกโฟลเดอร์ และ option ของ service ที่ไม่อยู่ในรายการที่อนุญาต
  - preview รันโค้ดที่ยังไม่ผ่านการรีวิว จึง **ไม่ได้รับ Vault secrets** และไม่ได้รับค่าที่แก้ไว้ใน `.env` ของ Stack หลัก ให้ใส่ค่าสำหรับ preview ในช่อง **Preview variables** (เก็บแบบเข้ารหัส, ไม่แสดงซ้ำ, ห้ามใส่ secret ของ production) PR จาก fork จะไม่ถูก Deploy
  - เปิดใช้เฉพาะกับ repository ที่ทุกคนซึ่ง push branch ได้เป็นผู้ที่ไว้ใจให้รัน container บนโหนดนั้น
  - **หลังอัปเกรดจากรุ่นก่อนหน้า:** Control Plane จะปิด preview ของ Git source เดิมทุกตัวหนึ่งครั้งตอนเริ่มทำงานครั้งแรก (รุ่นเก่าบันทึกค่า "เปิด" ให้ทุก source โดยผู้ใช้ไม่ได้เลือก) หากต้องการใช้ให้กด **Edit** ที่ source แล้วติ๊ก **Pull request previews**
- **Access control:** **จำกัดสิทธิ์ (Restricted)** เป็นค่าเริ่มต้น ใช้ RBAC ตามปกติ ส่วน **ผู้ดูแลระบบ (Administrators)** ให้เฉพาะ `superadmin` และ `org_admin` เห็นและจัดการ Stack ได้ และเลือกได้เฉพาะผู้ที่มี role ดังกล่าว ข้อจำกัดนี้มีผลกับ Stack ไม่รวมการเปิดดู Container โดยตรงผ่านหน้า Resources ซึ่งใช้สิทธิ์ของ Environment

### 5.6 Docker & Kubernetes Resources Console (`/resources`)
![GitOps Webhooks, Zone 3 Build Agent & K3s Multi-Doc Apply](assets/14-kubernetes-and-gitops-cicd-pipeline.jpg)

- **Docker Engine Mode:**
  - ค้นหาได้ครบทั้ง **Containers**, **Images** (พร้อม **CVE Scan**), **Volumes**, **Networks** (`internal: true`), **Events (60m)** และ **Host Audit** (ตรวจ Log-Driver ป้องกันดิสก์เต็ม)
  - กรอง Container ตาม `All | Running | Stopped | Unhealthy` และเรียงคอลัมน์ (`Name`, `Image`, `State / Status`)
  - **Sticky Container Inspector Bar:** เมื่อกด `Logs`, `Stats`, `Files`, `Terminal` หรือ `Inspect` แถว Container จะถูกไฮไลต์ พร้อมแถบ Inspector ด้านล่างให้สลับแท็บ `Logs | Terminal | Stats | Files | Inspect` บน Container เดิมได้ทันที (ปิดด้วย `Esc`) พร้อม Progress Bar CPU/Memory Real-Time ทุก 3 วินาที
- **Kubernetes / K3s Mode:**
  - สลับ **Namespace** และจัดการ **Pods** (ดู Logs / ลบเพื่อ Reschedule), **Deployments** (ป้อนจำนวน **Scale** 0–100 Replicas แบบเรียลไทม์), **Services**, **Namespaces** และกด **Apply YAML** รองรับ Multi-Document Manifest ในครั้งเดียว

### 5.7 Unified Environment Management (`/endpoints`) & Portainer.io Bridge (`/portainer`)
![Unified Environment Management (/endpoints)](assets/08-endpoints-environment-management.jpg)
![2-Step Environment Quick Setup Wizard & Per-Endpoint RBAC](assets/09-environment-quick-setup-wizard.jpg)
![Portainer.io Bridge & Zero-Downtime Migration](assets/06-portainer-migration-bridge.jpg)

- **Environments Console (`/endpoints`):** ค้นหาแบบ Debounce `250ms`, กด **Ping All** ทดสอบทุกโหนดพร้อมกัน, กรองตาม Source (`Compose Seaport` / `Portainer.io`) หรือ **Groups** (`Production`, `UAT`, `DevOps`), จัดการ **Tags**, ดูสแนปช็อตสถานะแบบเรียลไทม์ และลบแบบเลือกกลุ่มพร้อมตัวเลือกซิงค์ลบฝั่ง Portainer
- **2-Step Environment Quick Setup Wizard:** เลือกชนิดระบบ (`Docker Standalone`, `Docker Swarm`, `Podman`, `Kubernetes`, `ACI`, `Portainer.io Sync`) แล้วเลือกวิธีเชื่อมต่อ (`Seaport Outbound mTLS Agent`, `Portainer Agent :9001`, `Direct TLS API`, `Local Socket`) พร้อมสคริปต์ทั้ง `Linux & Windows WSL` และ `Windows WCS`
- **Per-Endpoint `Manage access`:** กำหนดสิทธิ์ราย Environment (`endpoint_admin`, `operator`, `helpdesk`, `read_only`) ป้องกัน IDOR
- **Portainer Bridge:** เชื่อม Portainer ด้วย `X-API-Key` ทำงานโหมด Co-existence, สั่ง Dry-Run Audit และย้าย Stack เข้า `/opt/stacks` โดย **Zero Container Downtime**

### 5.8 Projects & PaaS (`/projects`) — จัดแบ่ง 4 Sub-Tabs ชัดเจน
1. **Tenants & Quotas:** สร้าง/ลบ Organization, Project, Environment (ป้องกัน HTTP `409 Conflict` หากยังมี Stack อยู่) และกำหนด **Max Stacks Quota** ต่อองค์กร
2. **Envelope Vault:** บันทึก Secret แยก Scope (`org` / `project` / `env`) และกด **Rotate DEK** เพื่อหมุนกุญแจ AES-256-GCM ขององค์กรทั้งชุด
3. **Reverse Proxy:** ตั้งค่า Auto-TLS (`HTTP-01` หรือ Wildcard `DNS-01`), Geo-Region, Load Balancing Policy (`first` / `round_robin` / `least_conn`), Health Path และ Failover Upstreams พร้อม Badge สรุปในรายการ
4. **GitOps & Job Queue:** ตั้ง GitHub/GitLab HMAC Webhooks พร้อม Watch Paths, เปิด/ปิด **Pull request previews** และ Preview variables ต่อ Git source (ปุ่ม **Edit** โหลดค่าเดิมกลับมาแก้), กด Sync ทันที, กรอง Job Queue ตามสถานะ (`all | queued | running | failed | completed`), ปุ่ม Retry/Cancel และสวิตช์ **Auto-Refresh 5s**

### 5.9 Nodes, 30-Day FinOps & Dual-Path Backups (`/nodes`)
![Fleet Bulk Ops, FIFO Queue, Quotas & FinOps](assets/13-fleet-bulk-ops-and-quotas-finops.jpg)

- กรองโหนดตาม **Role** (`all | runtime | build | control`) และ **Status** (`all | online | maintenance | offline`) แสดงจุดชีพจรออนไลน์, เวลาที่ติดต่อล่าสุดแบบสัมพัทธ์ (`seen 12s ago`) และป้าย **`Cordoned • HTTP 409`** เมื่อสั่ง Cordon
- **30-Day FinOps Advisor & Cgroups v2 Sparkline:** กราฟ SVG พื้นที่ไล่ระดับพร้อมเส้นอ้างอิง P95, แนะนำการปรับขนาด (`downsize` / `right_sized` / `scale_up`) และสคริปต์ Compose Resource Limits พร้อมปุ่ม Copy
- **Dual-Path Backups:** ตั้งตาราง `cron` สำหรับ Restic Snapshot ของโฟลเดอร์ Stack รวมกับ DB Logical Dump ขึ้น S3
  - **ข้อมูลที่ต้องกรอก:** S3 Endpoint (เว้นว่าง = Amazon S3), Bucket (ใส่โฟลเดอร์ต่อท้ายได้ เช่น `backups/team-a`), **S3 Access Key / Secret Key** (เว้นได้ถ้าโหนดมีสิทธิ์อยู่แล้ว เช่น instance role) และ **Repository Password** ซึ่งใช้เข้ารหัส snapshot ทั้งหมดถูกเก็บแบบเข้ารหัสและไม่แสดงซ้ำ แก้ภายหลังได้ด้วยปุ่ม **Credentials** — เก็บ Repository Password ไว้อีกที่ด้วย เพราะถ้าไม่มีจะกู้คืนไม่ได้ และ Policy ที่ใช้ bucket เดียวกันต้องใช้รหัสเดียวกัน
  - **DB Service Name:** ชื่อ service ฐานข้อมูลในไฟล์ Compose ของ Stack นั้น (เช่น `db`) ระบบจะ dump เฉพาะ container ของ Stack นั้นเท่านั้น โดยอ่านชื่อผู้ใช้/รหัสผ่านจาก environment ของ container: PostgreSQL dump ทุกฐานข้อมูลพร้อม role, MariaDB/MySQL dump ทุกฐานข้อมูลด้วย root (หรือเฉพาะฐานข้อมูลของ application user หากไม่ทราบรหัส root), MongoDB dump ทั้งหมดเป็น archive
  - **สิ่งที่อยู่ใน snapshot:** โฟลเดอร์ Stack (ไฟล์ Compose, `.env`, โฟลเดอร์ข้างเคียง) และไฟล์ dump — **ไม่รวม named volume** (ระบบแจ้งชื่อ volume ที่ไม่ได้เก็บไว้ในข้อความของ Run) และ **ยังไม่ลบ snapshot เก่าตาม Retention อัตโนมัติ**
  - **สถานะ:** Run เป็น `completed` เฉพาะเมื่อมี snapshot จริงและ dump สำเร็จ คอลัมน์ Snapshot แสดง ID จริงจาก Restic หากไม่มี restic บนโหนด, ไม่มีรหัส หรือ dump ล้มเหลว จะเป็น `failed` พร้อมสาเหตุ Run ที่ล้มเหลวจะไม่ถูกรันซ้ำอัตโนมัติ
  - ปุ่ม **Restore Plan** สร้างคำสั่งกู้คืนจากข้อมูลจริงของ Run นั้น (repository, snapshot, ตำแหน่งไฟล์ dump, container และผู้ใช้ฐานข้อมูล) Run ที่ไม่มี snapshot (รวมถึง Run ที่บันทึกไว้ก่อนรุ่นนี้ซึ่งมี ID ขึ้นต้น `snap-` / `cron-`) จะแจ้งว่ากู้คืนไม่ได้

### 5.10 Private OCI Registries (`/registries`) & App Templates (`/templates`)
- **Registries:** จัดเก็บรหัสผ่าน Docker Hub, GHCR, Harbor, GitLab, AWS ECR, Custom OCI v2 แบบ Sealed in Vault พร้อมปุ่ม **Test Auth** และค้นหา
- **Templates & Blueprints:** กรองตามหมวดหมู่และค้นหา Blueprints มาตรฐาน, นำเข้า Portainer `templates.json` v3, หรือสร้าง **Custom Organization Blueprint** ขององค์กรเอง

### 5.11 Governance & Settings (`/settings`) — จัดแบ่ง 5 Sub-Tabs ชัดเจน
1. **Posture & Runtime:** ประเมิน **Security & Compliance Posture Scorecard** 8 ข้อ (`Grade A–F`) และดู Control Plane Footprint (Heap, Sys Memory, Goroutines, Connected Agents, Uptime แบบอ่านง่าย เช่น `3d 4h 12m`)
2. **Users & RBAC:** สร้างผู้ใช้ กำหนดและเพิกถอน Role Binding (`superadmin`, `org_admin`, `developer`, `viewer`) ในระดับ Domain
3. **Security, SSO & Tokens:** ตั้งค่า OIDC/SSO, เปลี่ยนรหัสผ่าน และออก **Personal Access Tokens (`spt_pat_`)** แยก Scope (`full`, `read_only`, `metrics_only`)
4. **Alerts & AI:** ตั้งค่า Slack/Discord/Telegram/Webhook (**ซ่อน secret token ท้าย URL ด้วย `••••` ใน UI เสมอ**), กด Active/Paused, Test Ping และตั้งค่า Ollama / OpenAI-Compatible AI Diagnostics (พร้อม Redaction อัตโนมัติ)
5. **Audit, IaC & Upgrade:** ค้นหา Audit Log (Debounce `250ms`) และ Export CSV, ตรวจ Swarm Conflict, สร้างคำสั่ง Zero-Interrupt Upgrade, Export **OpenTofu/Terraform `.tf`**, ดูตัวอย่าง Prometheus `/api/v1/metrics`, และดาวน์โหลด **Sanitized Org Snapshot (`.json`)**

---

## บทที่ 6: การดูแลรักษา การอัปเกรด และการแก้ไขปัญหา (Operations Runbook)

### 6.1 คำสั่งตรวจสอบสุขภาพระบบและประสิทธิภาพ

```bash
# 1. ตรวจสอบความพร้อม Control Plane API
curl -fsS http://127.0.0.1:8080/api/v1/health

# 2. ตรวจสอบการทำงานของ HTTP Gzip Compression (Header ต้องมี Content-Encoding: gzip)
curl -sI -H "Accept-Encoding: gzip" http://127.0.0.1:8080/api/v1/health | grep -i content-encoding

# 3. ดู Log การทำงานของ Control Plane (Docker Compose / Systemd)
docker compose -f deploy/single-node/compose.yaml logs -f --tail=150 seaport
sudo journalctl -u seaport -f -n 150
```

### 6.2 การสำรองและกู้คืนข้อมูล Backup (Restic + Database Dump)

ใช้ปุ่ม **Restore Plan** ของ Run ที่ต้องการเพื่อให้ได้คำสั่งที่ตรงกับ snapshot นั้น ขั้นตอนโดยรวม:

```bash
# 1. ใส่รหัสของ repository และกุญแจ S3 (ค่าเดียวกับที่ตั้งใน Backup Policy)
export RESTIC_PASSWORD='<repository password>' AWS_ACCESS_KEY_ID='<S3 access key>' AWS_SECRET_ACCESS_KEY='<S3 secret key>'

# 2. ตรวจสอบ Snapshot ใน S3 Repository (Snapshot ของ Stack มี tag stack=<ชื่อ Stack>)
restic -r s3:https://s3.example.com/seaport-backups snapshots --tag stack=my-stack

# 3. กู้คืนไปยังโฟลเดอร์ชั่วคราวก่อนเสมอ (ไฟล์อยู่ใต้ path เดิมแบบเต็ม เช่น /tmp/seaport-restore/opt/stacks/...)
restic -r s3:https://s3.example.com/seaport-backups restore <snapshot-id> --target /tmp/seaport-restore

# 4. กู้คืนฐานข้อมูลจากไฟล์ dump ใน /tmp/seaport-restore/opt/stacks/.backups/<project>/<stack>/
#    (หยุด container ของแอปก่อน แล้วใช้คำสั่งจาก Restore Plan เช่น)
docker exec -i <db-container> pg_restore -U <user> --clean --if-exists --create -d postgres < /tmp/seaport-restore/opt/stacks/.backups/<project>/<stack>/postgres-<database>.dump
```

### 6.3 ตารางแก้ไขปัญหาที่พบบ่อย (Troubleshooting)

| อาการที่พบ | สาเหตุที่เป็นไปได้ | วิธีแก้ไขที่แนะนำ |
| :--- | :--- | :--- |
| **Deploy ล้มเหลวด้วย `HTTP 409`** | โหนดปลายทางอยู่ในโหมด Cordon (`maintenance`) หรือมี Container ชื่อชนกัน | กด **Resume** โหนดในหน้า `/nodes` หรือตรวจชื่อ Container ที่ซ้ำ |
| **สคริปต์ Agent ยังชี้โดเมนเก่า** | ค่า `SEAPORT_PUBLIC_URL` ใน `.env` ยังไม่ได้อัปเดต | แก้ไข `SEAPORT_PUBLIC_URL` ใน `.env` แล้วรัน `docker compose up -d` ใหม่ |
| **Stack Discovery ขึ้น 0 ทั้งที่มี Container** | รันบน Daemon อื่นที่ไม่ใช่ Environment ที่เลือก หรือไม่มี Label `com.docker.compose.project` | ตรวจสอบ **Active Environment** มุมซ้ายบน แล้วกด **Scan Host** ใหม่ |
| **WebSocket Terminal / SSE Logs ค้างผ่าน Reverse Proxy** | Proxy ต้นทางยังไม่ส่งต่อ `Upgrade: websocket` หรือปิด Buffer ช้า | ตรวจสอบให้ Nginx/Caddy/Cloudflare เปิด WebSockets และปิด Response Buffering สำหรับ SSE |
| **ไม่พบไฟล์ใน Container หลังอัปเกรดไบนารี** | ใช้ Docker image เก่าที่ยังไม่รวม `web/dist` ล่าสุด | สั่ง build ใหม่ด้วย `.\scripts\build.ps1` หรือ `docker compose up -d --build` |
