# คู่มือการติดตั้ง ตั้งค่า และใช้งานบน Ubuntu 26.04 LTS
## แพลตฟอร์ม Compose Seaport v2.1 (File-First Docker Compose & Self-Hosted PaaS)

**รหัสเอกสาร:** DOC-10-UBUNTU-26-04-GUIDE  
**เวอร์ชัน:** 2.1 (ดูคู่มือฉบับรวมทุกแพลตฟอร์มได้ที่ [11_installation_and_user_manual_v2_1.md](11_installation_and_user_manual_v2_1.md))  
**ระบบปฏิบัติการเป้าหมาย:** Ubuntu 26.04 LTS (`x86_64` / `arm64`) + Docker Engine v29+ + Docker Compose v5+

![Compose Seaport Hero Banner](assets/01-hero-banner.jpg)

---

## สารบัญ
1. [บทที่ 1: ภาพรวมระบบและความต้องการขั้นต่ำบน Ubuntu 26.04 LTS](#บทที่-1-ภาพรวมระบบและความต้องการขั้นต่ำบน-ubuntu-2604-lts)
2. [บทที่ 2: การเตรียมเครื่อง Ubuntu 26.04 LTS และ Docker Engine v29](#บทที่-2-การเตรียมเครื่อง-ubuntu-2604-lts-และ-docker-engine-v29)
3. [บทที่ 3: คู่มือการติดตั้ง Compose Seaport (4 รูปแบบ)](#บทที่-3-คู่มือการติดตั้ง-compose-seaport-4-รูปแบบ)
4. [บทที่ 4: คู่มือการตั้งค่าระบบอย่างละเอียด (Configuration Reference)](#บทที่-4-คู่มือการตั้งค่าระบบอย่างละเอียด-configuration-reference)
5. [บทที่ 5: คู่มือการใช้งานแพลตฟอร์มครบทุกเมนู (User Manual)](#บทที่-5-คู่มือการใช้งานแพลตฟอร์มครบทุกเมนู-user-manual)
6. [บทที่ 6: การดูแลรักษาและการแก้ไขปัญหาที่พบบ่อย (Runbook & Troubleshooting)](#บทที่-6-การดูแลรักษาและการแก้ไขปัญหาที่พบบ่อย-runbook--troubleshooting)
7. [บทที่ 18: ระบบประสิทธิภาพสูงสุดและ UX/UI ระดับสากลใน Compose Seaport v2.1](#18-ระบบประสิทธิภาพสูงสุดและ-uxui-ระดับสากลใน-compose-seaport-v21)

---

## บทที่ 1: ภาพรวมระบบและความต้องการขั้นต่ำบน Ubuntu 26.04 LTS

**Compose Seaport** ออกแบบบนสถาปัตยกรรม 3 โซน (**Control Plane**, **Managed Runtime Node** และ **Dedicated Build Zone**) โดยใช้ฐานข้อมูลเชิงสัมพันธ์ล้วน (SQLite WAL หรือ PostgreSQL 16+) และทำงานแบบ **File-First** บน `/opt/stacks` จึงกินหน่วยความจำขณะว่างต่ำเป็นพิเศษ (Control Plane ใช้ RAM ขณะว่างเพียง $\approx 17\text{--}95\text{ MB}$)

![3-Zone Hybrid Control Plane Topology](assets/02-3zone-architecture.jpg)

### 1.1 สเปกเครื่อง Ubuntu 26.04 LTS ที่แนะนำ

| บทบาทของเซิร์ฟเวอร์ | CPU ขั้นต่ำ / แนะนำ | RAM ขั้นต่ำ / แนะนำ | พื้นที่ดิสก์ (SSD/NVMe) | หมายเหตุ |
| :--- | :--- | :--- | :--- | :--- |
| **Single-Node All-in-One** | 1 vCPU / 2 vCPU | 1 GB / 2–4 GB | 20 GB+ | ใช้ SQLite WAL + Caddy v2 บนเครื่องเดียว |
| **Zone 1: Control Plane** | 1 vCPU / 2 vCPU | 1 GB / 2 GB | 20 GB+ | รัน `seaport` + PostgreSQL 16 (ไม่รันแอปผู้ใช้) |
| **Zone 2: Managed Runtime Node** | ตามแอปผู้ใช้ | ตามแอปผู้ใช้ | 40 GB+ | รัน `seaport-agent` + แอป Docker Compose จริง |
| **Zone 3: Dedicated Build Server** | 2 vCPU / 4+ vCPU | 4 GB / 8 GB | 50 GB+ | เผื่อพื้นที่ BuildKit GC อย่างน้อย `10 GB` เสมอ |

### 1.2 พอร์ตเครือข่ายและไฟร์วอลล์ (Network & Firewall Matrix)

| โซน / บริการ | พอร์ต | ทิศทาง | คำอธิบาย |
| :--- | :---: | :--- | :--- |
| **Zone 1: Web UI & API / Webhooks** | `8080` (หรือ `443` ผ่าน Proxy) | Inbound | หน้า Web IDE, REST API, SSE Logs, WebSocket Terminal, Git Webhooks |
| **Zone 1: Outbound Tunnel Hub** | `8443` (TCP/TLS 1.3) | Inbound | รับการเชื่อมต่อ **mTLS + yamux** ขาออกจาก `seaport-agent` |
| **Zone 2: Runtime Node Web Traffic** | `80`, `443` | Inbound | ทราฟฟิกเว็บแอปพลิเคชันของผู้ใช้ผ่าน Caddy v2 / Traefik v3 |
| **Zone 2 & Zone 3: Agent Management** | **ไม่ต้องเปิดพอร์ตขาเข้า** | **Outbound เท่านั้น** | Agent ทะลุ NAT/Firewall เชื่อมไปยัง Zone 1 พอร์ต `8443` อัตโนมัติ |

---

## บทที่ 2: การเตรียมเครื่อง Ubuntu 26.04 LTS และ Docker Engine v29

> [!TIP]
> หากต้องการติดตั้งแบบอัตโนมัติในคำสั่งเดียว สามารถข้ามไปดูวิธีรันสคริปต์ `scripts/install-ubuntu-26.04.sh` ในบทที่ 3.1 ได้ทันที

### 2.1 อัปเดตระบบและตรวจสอบ Cgroups v2
Ubuntu 26.04 LTS เปิดใช้งาน Unified Cgroups v2 เป็นค่าเริ่มต้น ให้ตรวจสอบด้วยคำสั่ง:

```bash
sudo apt-get update && sudo apt-get upgrade -y
sudo apt-get install -y ca-certificates curl gnupg openssl ufw restic rclone git

# ตรวจสอบ Cgroups v2 (ต้องแสดงรายการ เช่น cpuset cpu io memory pids)
cat /sys/fs/cgroup/cgroup.controllers
```

### 2.2 ติดตั้ง Docker Engine v29+ และ Compose Plugin อย่างถูกต้อง
ใช้รูปแบบ GPG Keyring สมัยใหม่ที่ `/etc/apt/keyrings/docker.asc`:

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

# ตรวจสอบเวอร์ชัน
docker version
docker compose version
```

### 2.3 ตั้งค่า `/etc/docker/daemon.json` (ป้องกันดิสก์เต็มจาก Log)
Docker ค่าเริ่มต้นใช้ `json-file` แบบไม่จำกัดขนาด ซึ่งทำให้ Disk เต็มได้ง่ายบน Production แนะนำให้ตั้งเป็น `local` driver ที่บีบอัดและหมุนไฟล์อัตโนมัติ:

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
```

> [!WARNING]
> หากวางแผนใช้ **Optional Docker Swarm Mode** ในอนาคต ห้ามเปิด `"live-restore": true` เพราะ Swarm ขัดแย้งกับการตั้งค่านี้ (Compose Seaport มีตัวตรวจเตือนอัตโนมัติในเมนู **Settings**)

### 2.4 ตั้งค่า Firewall (`ufw`) และโฟลเดอร์ `/opt/stacks`

```bash
# เตรียมโฟลเดอร์ File-First Source of Truth
sudo mkdir -p /opt/stacks /var/lib/seaport
sudo chmod 750 /opt/stacks /var/lib/seaport

# ตั้งค่า UFW สำหรับ Control Plane / Single-Node
sudo ufw allow OpenSSH
sudo ufw allow 80/tcp
sudo ufw allow 443/tcp
sudo ufw allow 8080/tcp
sudo ufw allow 8443/tcp
sudo ufw --force enable
sudo ufw status
```

---

## บทที่ 3: คู่มือการติดตั้ง Compose Seaport (4 รูปแบบ)

![Compose Seaport v2.1 Deployment Topologies and Install Matrix](assets/19-deployment-topologies-and-install-matrix.jpg)

ดึงซอร์สโค้ดลงเครื่อง Ubuntu 26.04 LTS ก่อนเริ่มติดตั้ง:

```bash
git clone https://github.com/kingpac-dev/Compose-Seaport.git /opt/compose-seaport
cd /opt/compose-seaport
```

### รูปแบบที่ 1: ติดตั้งอัตโนมัติด้วยสคริปต์ Ubuntu 26.04 (แนะนำสำหรับเริ่มต้นเร็วที่สุด)
สคริปต์ [install-ubuntu-26.04.sh](file:///d:/GitHub/Compose-Seaport/scripts/install-ubuntu-26.04.sh) จะตรวจ OS, Cgroups v2, ติดตั้ง Docker + Restic/Rclone, ตั้งค่า `daemon.json`, สร้าง `SEAPORT_MASTER_KEK` แบบสุ่ม 32 ไบต์, ตั้งค่า UFW และเปิด Container ให้อัตโนมัติ:

```bash
# โหมด Single-Node (SQLite WAL + Caddy v2)
sudo bash scripts/install-ubuntu-26.04.sh \
  --mode single-node \
  --public-url https://seaport.example.com \
  --configure-ufw

# หรือโหมด Cluster Control Plane (PostgreSQL 16 + River Queue)
sudo bash scripts/install-ubuntu-26.04.sh \
  --mode cluster-control-plane \
  --public-url https://seaport.example.com \
  --configure-ufw
```

### รูปแบบที่ 2: ติดตั้งแบบ Single-Node All-in-One ด้วย Docker Compose
เหมาะสำหรับ VPS 1 เครื่อง ใช้ [deploy/single-node/compose.yaml](file:///d:/GitHub/Compose-Seaport/deploy/single-node/compose.yaml):

```bash
cd /opt/compose-seaport/deploy/single-node
cp .env.example .env

# สร้างคีย์เข้ารหัส 32-byte และ JWT Secret
sed -i "s|0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef|$(openssl rand -hex 32)|" .env
sed -i "s|replace-with-random-secret-at-least-32-chars|$(openssl rand -base64 48 | tr -d '\n')|" .env

# แก้ไข SEAPORT_PUBLIC_URL ใน .env ให้ตรงกับโดเมนหรือ IP จริง แล้วรัน
nano .env
docker compose up -d --build
docker compose logs -f seaport
```

> [!IMPORTANT]
> Caddy sidecar ในโหมดนี้ใช้ `network_mode: "service:seaport"` โดยไม่ Mount Docker Socket และผูก Admin API ไว้เฉพาะ `127.0.0.1:2019` เพื่อความปลอดภัยสูงสุด

### รูปแบบที่ 3: ติดตั้งแบบ Multi-Host Production Cluster (แยก 3 โซน)
1. **เครื่อง Zone 1 (Control Plane + PostgreSQL 16):**
   ```bash
   cd /opt/compose-seaport/deploy/production-cluster
   cp .env.example .env
   # ตั้งค่า POSTGRES_PASSWORD, SEAPORT_MASTER_KEK, SEAPORT_JWT_SECRET, SEAPORT_PUBLIC_URL
   nano .env
   docker compose -f compose.control-plane.yaml up -d --build
   ```
2. **เครื่อง Zone 2 (Managed Runtime Node หลัง NAT/Firewall):**
   - เปิดหน้าเว็บ Control Plane → เมนู **Nodes & Backups** → กดสร้าง **Add Outbound Node (mTLS)** เพื่อรับ One-Time Join Token (`spt_...`)
   - จากนั้นรันบนเครื่อง Ubuntu 26.04 ปลายทาง:
   ```bash
   cd /opt/compose-seaport
   SEAPORT_CONTROL_URL="https://seaport.example.com" \
   SEAPORT_TUNNEL_ADDR="seaport.example.com:8443" \
   SEAPORT_JOIN_TOKEN="spt_paste_token_here" \
   sudo -E sh scripts/install-agent.sh

   sudo docker compose --env-file /var/lib/seaport-agent/agent.env \
     -f deploy/production-cluster/compose.runtime-node.yaml up -d --build
   ```
3. **เครื่อง Zone 3 (Dedicated Build Server — ตัวเลือกเสริม):**
   ```bash
   cd /opt/compose-seaport/deploy/production-cluster
   docker compose -f compose.build-node.yaml up -d --build
   ```

### รูปแบบที่ 4: ติดตั้งแบบ Bare-Metal Static Binary + `systemd`
เหมาะสำหรับผู้ที่ต้องการรันไบนารี Go ตรงบนโฮสต์ Ubuntu 26.04 โดยไม่ห่อหุ้ม Control Plane ในคอนเทนเนอร์:

1. **คอมไพล์หรือคัดลอก Static Binaries ไปยัง `/usr/local/bin/`:**
   ```bash
   # หากต้องการ Build บน Ubuntu 26.04 (ต้องมี Go 1.26+ และ Node 22+)
   cd /opt/compose-seaport
   make build-linux
   sudo install -m 0755 dist/seaport-linux-amd64 /usr/local/bin/seaport
   sudo install -m 0755 dist/seaport-compose-linux-amd64 /usr/local/bin/seaport-compose
   sudo install -m 0755 dist/seaport-upgrader-linux-amd64 /usr/local/bin/seaport-upgrader
   ```
   *(สำหรับเครื่อง ARM64 ให้เปลี่ยนเป็น `*-linux-arm64`)*

2. **สร้างไฟล์ Environment `/etc/seaport/seaport.env`:**
   ```bash
   sudo mkdir -p /etc/seaport /var/lib/seaport /opt/stacks
   sudo tee /etc/seaport/seaport.env >/dev/null <<EOF
   SEAPORT_ENV=production
   SEAPORT_DB_DRIVER=sqlite
   SEAPORT_DB_DSN=/var/lib/seaport/seaport.db
   SEAPORT_DATA_DIR=/var/lib/seaport
   SEAPORT_STACKS_DIR=/opt/stacks
   SEAPORT_HTTP_ADDR=:8080
   SEAPORT_TUNNEL_ADDR=:8443
   SEAPORT_PUBLIC_URL=https://seaport.example.com
   SEAPORT_MASTER_KEK=$(openssl rand -hex 32)
   SEAPORT_JWT_SECRET=$(openssl rand -base64 48 | tr -d '\n')
   SEAPORT_ALLOW_PRIVATE_URLS=true
   EOF
   sudo chmod 600 /etc/seaport/seaport.env
   ```

3. **เปิดใช้งาน `systemd` Service:**
   ```bash
   sudo cp deploy/systemd/seaport.service /etc/systemd/system/seaport.service
   sudo systemctl daemon-reload
   sudo systemctl enable --now seaport
   sudo systemctl status seaport
   ```

---

## บทที่ 4: คู่มือการตั้งค่าระบบอย่างละเอียด (Configuration Reference)

### 4.1 ตัวแปรสภาพแวดล้อมทั้งหมดของ Control Plane (`SEAPORT_*`)

| ตัวแปร | ค่าเริ่มต้น | บังคับใน Production? | คำอธิบาย |
| :--- | :--- | :---: | :--- |
| `SEAPORT_ENV` | `development` | แนะนำ `production` | หากตั้งเป็น `production` ระบบจะบังคับให้กำหนด `SEAPORT_MASTER_KEK` |
| `SEAPORT_MASTER_KEK` | *(สร้างชั่วคราวใน dev)* | **บังคับ (32B)** | กุญแจหลัก 256-bit (Hex 64 ตัวอักษร หรือ Base64) สำหรับ Envelope Vault **ห้ามทำหาย** |
| `SEAPORT_JWT_SECRET` | *(สุ่มเมื่อเริ่ม)* | **แนะนำให้ล็อกค่า** | คีย์ลงนาม Session JWT; หากไม่ตั้งค่า Session จะหลุดเมื่อรีสตาร์ท |
| `SEAPORT_DB_DRIVER` | `sqlite` | เลือกได้ | `sqlite` (WAL Mode) หรือ `postgres` (PostgreSQL 16+ พร้อม River Queue) |
| `SEAPORT_DB_DSN` | `./data/seaport.db` | บังคับเมื่อใช้ `postgres` | พาธไฟล์ SQLite หรือ Connection String `postgres://user:pass@host:5432/db` |
| `SEAPORT_DATA_DIR` | `./data` | ระบุ | ที่เก็บ Ed25519 Internal CA (`pki/ca.crt`, `ca.key`) และไฟล์ระบบ |
| `SEAPORT_STACKS_DIR` | `/opt/stacks` | ระบุ | โฟลเดอร์ File-First สำหรับเก็บ `compose.yaml` และ `.env` ราย Stack |
| `SEAPORT_HTTP_ADDR` | `:8080` | ระบุ | พอร์ต Web UI, API, SSE, WebSocket และ Git Webhooks |
| `SEAPORT_TUNNEL_ADDR` | `:8443` | ระบุ | พอร์ตรับ Outbound `mTLS + yamux` จาก Host Agents |
| `SEAPORT_PUBLIC_URL` | `http://localhost:8080` | **ควรตั้งตรง URL จริง** | ใช้สร้างคำสั่งติดตั้ง Agent (`install.sh`) และลิงก์ Webhook |
| `SEAPORT_DEFAULT_PROXY` | `caddy` | เลือกได้ | `caddy` (แนะนำ: Admin API 127.0.0.1:2019) หรือ `traefik` |
| `SEAPORT_ALLOW_PRIVATE_URLS` | `false` | ตั้ง `true` เมื่อเชื่อม LAN | อนุญาตให้ Portainer Bridge / Webhook เชื่อมต่อ IP ภายใน/LAN (`10.x`, `172.x`, `192.168.x`) |
| `SEAPORT_ADMIN_EMAIL` | *(ว่าง)* | ตัวเลือก | สร้าง Superadmin อัตโนมัติแบบ Headless (ข้ามหน้า Wizard เมื่อ DB ว่าง) |
| `SEAPORT_ADMIN_PASSWORD` | *(ว่าง)* | ตัวเลือก | รหัสผ่านสำหรับ Headless Bootstrap (ต้อง ≥ 8 ตัวอักษร) |
| `SEAPORT_COMPOSE_RUNNER` | *(ค้นหาอัตโนมัติ)* | ตัวเลือก | ระบุพาธเต็มของไบนารี `seaport-compose` หากไม่ได้อยู่ใน `$PATH` |

### 4.2 ตัวแปรสภาพแวดล้อมของ Outbound Host Agent (`seaport-agent`)

| ตัวแปร | ค่าเริ่มต้น | คำอธิบาย |
| :--- | :--- | :--- |
| `SEAPORT_CONTROL_URL` | *(บังคับครั้งแรก)* | URL ของ Control Plane เช่น `https://seaport.example.com` |
| `SEAPORT_JOIN_TOKEN` | *(ใช้ครั้งเดียว)* | Token `spt_...` สำหรับขอรับ Ed25519 Client Certificate |
| `SEAPORT_TUNNEL_ADDR` | *(จากผล Enroll)* | ปลายทาง TCP/TLS ของ Tunnel Hub เช่น `seaport.example.com:8443` |
| `SEAPORT_AGENT_DATA_DIR` | `/var/lib/seaport-agent` | ที่เก็บ `agent-creds.json` (Ed25519 mTLS Cert/Key) |
| `SEAPORT_STACKS_DIR` | `/opt/stacks` | โฟลเดอร์ File-First บนโหนดรันงาน |
| `SEAPORT_PROXY_DRIVER` | `caddy` | `caddy` หรือ `traefik` |
| `SEAPORT_CADDY_ADMIN` | `http://127.0.0.1:2019` | ต้องเป็น Loopback เท่านั้น (ระบบบังคับตรวจสอบเพื่อป้องกันการเปิด Admin API สู่ภายนอก) |

### 4.3 การรักษาความปลอดภัย 4 ชั้น & Envelope Vault

![4-Layer Defense-in-Depth & Envelope Vault](assets/05-security-defense-in-depth.jpg)

- **การสำรอง `SEAPORT_MASTER_KEK`:** คีย์นี้ไม่ได้ถูกบันทึกลงในฐานข้อมูล ใช้สำหรับห่อหุ้ม Tenant DEK (`AES-256-GCM`) หากคีย์นี้สูญหายจะไม่สามารถถอดรหัสความลับใน Vault หรือ Portainer API Key ได้ กรุณาสำรองไว้ใน Password Manager / KMS องค์กร
- **เกราะป้องกันที่ทำงานอัตโนมัติ:** ทุก Stack ถูกจำกัดสิทธิ์ด้วย `os.OpenRoot`, ชื่อต้องตรง Regex `^[a-z0-9][a-z0-9_-]{0,62}$`, ป้องกัน `sh -c`, และบล็อกการ Mount `/etc`, `/var/run/docker.sock`, `/` สำหรับผู้ใช้ที่ไม่ใช่ Superadmin

### 4.4 การตั้งค่า HTTPS Reverse Proxy (Caddy / Traefik) และ OIDC / Casbin RBAC
1. **Reverse Proxy & Wildcard TLS:** ไปที่เมนู **Projects & PaaS → Pluggable Reverse Proxy** เลือก Stack, ใส่โดเมน (เช่น `app.example.com` หรือ `*.app.example.com`), Upstream (เช่น `172.18.0.5:8080`) และเลือก `HTTP-01` หรือ `Wildcard ACME DNS-01` (Cloudflare / AWS Route53 / OVH)
2. **OIDC / SSO:** กำหนด Redirect URI ที่ผู้ให้บริการ IdP (Keycloak, Authentik, Google Workspace, Microsoft Entra ID) เป็น `<SEAPORT_PUBLIC_URL>/api/v1/auth/oidc/callback` แล้วบันทึก Issuer URL, Client ID, Client Secret
3. **Casbin Domain RBAC:** ไปที่ **Governance & Settings → Users & Casbin Domain RBAC** เพิ่มผู้ใช้และผูกสิทธิ์ระดับ `org_admin`, `developer`, หรือ `viewer` แยกตามขอบเขต `org:project:env`

---

## บทที่ 5: คู่มือการใช้งานแพลตฟอร์มครบทุกเมนู (User Manual)

![Compose Seaport Web IDE Preview](assets/07-web-ide-dashboard-preview.jpg)

### 5.1 First-Run Setup Wizard และการสลับภาษา (EN / TH)
1. เปิดเบราว์เซอร์ไปยัง `http://<server-ip>:8080` (หรือโดเมน HTTPS ของคุณ)
2. ในการเปิดใช้งานครั้งแรก ระบบจะแสดงหน้า **Setup Wizard** ให้กรอกอีเมลผู้ดูแลระบบ รหัสผ่าน (≥ 8 ตัวอักษร) ชื่อ Organization, Project และ Environment เริ่มต้น แล้วกด **Initialize Platform**
3. ที่มุมซ้ายล่างของแถบเมนูสามารถคลิกปุ่ม **`ไทย (TH)` / `EN`** เพื่อสลับภาษาหน้าจอได้ทันที

### 5.2 Dashboard และการรับช่วงต่อ Stack จาก CLI / ดิสก์
- ใช้ดูภาพรวมจำนวน Stacks, โหนดที่ออนไลน์, คอนเทนเนอร์ และคิวงานล่าสุด
- **CLI & Disk Stack Discovery:** กดปุ่ม **Scan Host** เพื่อค้นหา Compose Stack ที่เคยรันด้วยคำสั่ง `docker compose up` บนเครื่องมาก่อน (อ่านจาก Label `com.docker.compose.project`) หรือโฟลเดอร์ที่มีอยู่แล้วใน `/opt/stacks` แล้วกด **Adopt File-First** เพื่อรับเข้ามาบริหารต่อโดยไม่ติดข้อจำกัด *Limited Control*

### 5.3 Stacks & Web IDE (แนวทาง File-First 100%)

![File-First Single Source of Truth](assets/03-file-first-workflow.jpg)

1. กด **New Stack** ตั้งชื่อเป็นตัวพิมพ์เล็ก (`a-z`, `0-9`, `-`, `_`) และเลือกโหนดปลายทาง
2. **Monaco YAML Editor:** แก้ไข `compose.yaml` (พร้อมตรวจสอบ Schema) คู่กับแท็บ `.env (Interpolation)` ทางด้านขวา
3. **Resolved Preview & Env Precedence:** กดปุ่ม **Resolved Preview** เพื่อเรียก `seaport-compose` ประมวลผลค่าจริงหลังแทนที่ตัวแปรจาก `.env` พร้อมดูตารางลำดับความสำคัญระหว่าง `.env` กับ `environment` และคำเตือน Pre-Flight
4. **Security Lint:** กด **Security Lint** เพื่อตรวจจับความเสี่ยง เช่น `privileged: true`, `network_mode: host`, `latest` tag หรือขาด `healthcheck`
5. **Service Topology:** เปิดแท็บ **Service Topology** เพื่อดูแผนผังเชื่อมโยง Service, Network (แสดงป้าย `internal: true`) และ Volume ที่จัดวางอัตโนมัติด้วย ELK
6. **Live SSE Logs:** กด **Deploy / Up** แล้วดูผลลัพธ์แบบเรียลไทม์ผ่าน SSE Virtualized Log Viewer (รองรับหลายพันบรรทัดและซ่อน Secret อัตโนมัติ)
7. **การปกป้องข้อมูลเมื่อลบ Stack:** เมื่อกดลบ Stack ระบบจะสั่ง `docker compose down` และลบเฉพาะไฟล์ config ในโฟลเดอร์ Stack แต่ **จะไม่ลบโฟลเดอร์ Bind Mount ข้อมูลแอปของคุณโดยอัตโนมัติ**

### 5.4 การทำ Zero-Downtime Rolling Update

![4-Step Non-Swarm Zero-Downtime Rolling Update](assets/04-zero-downtime-rollout.jpg)

ปุ่ม **Rollout** เปลี่ยน container ที่อยู่หลัง Reverse Proxy โดยไม่มีคำขอล้มเหลว: เริ่ม container ใหม่คู่กับตัวเดิม → รอจนพร้อม → สลับ Proxy Route → รอคำขอค้าง 15 วินาที → ลบตัวเดิม สิ่งที่ต้องมี:
- **Proxy Route ของ Stack** (หน้า **Projects & PaaS → Reverse Proxy**) ที่ Upstream ชี้ไปยัง container ของ service นั้น เพราะการสลับ Route คือสิ่งที่ย้ายทราฟฟิก หากไม่มี Route ปุ่ม Rollout จะหยุดพร้อมแจ้งเหตุผลก่อนแตะ container ใด ๆ ให้ใช้ `Pull` แล้ว `Up` แทน (มีช่วงหยุดสั้น ๆ)
- service หลัง Route ต้องรัน 1 container และไม่กำหนด `container_name:` หรือ Static Host `ports:` (รับทราฟฟิกผ่าน Reverse Proxy แทน) หากมี Rollout จะหยุดก่อนเริ่มเช่นกัน
- ควรกำหนด `healthcheck:` ใน Service และ Health Path ใน Route — หาก container ใหม่ไม่พร้อมภายใน 2 นาที ระบบจะลบตัวใหม่ทิ้ง ตัวเดิมให้บริการต่อ 100% และ log ท้ายของตัวใหม่จะอยู่ในประวัติ Deployment

### 5.5 Docker Resources (จัดการระดับล่างเทียบเท่า Portainer)
- **Containers:** สั่ง Start / Stop / Restart, เปิดดู Logs แบบ SSE, และเปิด **Web Terminal** (`@xterm/xterm` รองรับการปรับขนาดหน้าจออัตโนมัติ)
- **Images & CVE Scan:** ตรวจสอบขนาดอิมเมจ และกด **CVE Scan** เพื่อสแกนช่องโหว่ด้วย Trivy/Grype (หากติดตั้งไว้บนโหนด)
- **Volumes & Archive File Browser:** กดปุ่มโฟลเดอร์บนคอนเทนเนอร์เพื่อสำรวจและอ่านไฟล์ภายใน Volume/Container ผ่าน Docker Archive API
- **Networks:** สร้างเครือข่ายใหม่พร้อมตัวเลือก **`internal: true`** เพื่อตัดการเชื่อมต่ออินเทอร์เน็ตขาออกสำหรับฐานข้อมูลหรือบริการภายใน

### 5.6 Projects & PaaS (Secrets Vault, GitOps Webhooks, Job Queue)
- **Envelope Secrets Vault:** เพิ่ม Secret ตามลำดับชั้น `org` → `project` → `env` (ระดับล่างกว่าจะ override ระดับบน) ข้อมูลถูกเข้ารหัส AES-256-GCM และปิดบังเป็น `[REDACTED]` ใน Logs เสมอ
- **GitOps Webhooks:** ผูก Repository และ Watch Paths (เช่น `apps/web/**` สำหรับ Monorepo) โดยชี้ Webhook จาก GitHub/GitLab มาที่:
  `POST <SEAPORT_PUBLIC_URL>/api/v1/webhooks/git/<stackId>` พร้อม Secret เพื่อตรวจลายเซ็น HMAC-SHA256
- **Transactional Job Queue:** ตรวจสอบคิวงาน Deploy/Build ทุกงานเรียงตามลำดับ Per-Service FIFO และกู้คืนงานค้างอัตโนมัติหาก Worker ล่ม

### 5.7 Nodes, Cgroups v2 Telemetry & Dual-Path Backups
- **Cgroups v2 Live Telemetry:** กดดู Telemetry ของแต่ละโหนดเพื่อตรวจดู:
  - **Working Memory จริง** ($\text{memory.current} - \text{inactive\_file}$)
  - **High Shmem Usage Alert:** เตือนเมื่อ `shmem > 25%` ของ Working Memory (พบบ่อยใน Postgres/Redis)
  - **CFS Throttling Alert:** เตือนเมื่อ CPU ถูกบีบความเร็วเกิน `5%`
- **Dual-Path Backup Policy:** เลือก Stack, ปลายทาง S3, รอบ Cron, ชนิดฐานข้อมูล และชื่อ service ฐานข้อมูลในไฟล์ Compose (เช่น `db`) พร้อมกรอก **S3 Access Key / Secret Key** และ **Repository Password** (เก็บแบบเข้ารหัส ไม่แสดงซ้ำ แก้ได้ด้วยปุ่ม **Credentials**) Snapshot เก็บโฟลเดอร์ Stack และไฟล์ dump ของฐานข้อมูลไว้ด้วยกัน ไม่รวม named volume และยังไม่ลบ snapshot เก่าอัตโนมัติ Run จะเป็น `completed` เฉพาะเมื่อมี snapshot จริง รายละเอียดอยู่ในคู่มือ v2.1 หัวข้อ 5.9

### 5.8 ศูนย์บริหารจัดการ Environments (`/endpoints`), Groups, Tags & Quick Setup Wizard

![Unified Environment Management (/endpoints)](assets/08-endpoints-environment-management.jpg)

เมนู **Environments (`/endpoints`)** คือศูนย์กลางจัดการโครงสร้างพื้นฐานทุกโหนดและคลัสเตอร์ในระบบเดียว (รองรับ `Docker Standalone`, `Docker Swarm`, `Podman`, `Kubernetes`, `ACI` และ Environments ที่ซิงค์มาจาก `Portainer.io`) โดยมีองค์ประกอบหลักดังนี้:

#### 5.8.1 ตัวสลับ Active Environment บนแถบเมนู (Sidebar Switcher)
- ที่มุมซ้ายบนของเมนูหลักจะมีช่อง **Active Environment** สำหรับเลือก Environment เป้าหมายที่ต้องการทำงานด้วย (ค่าเริ่มต้นคือ `local`)
- เมื่อเลือก Environment ใดแล้ว เปิดเมนู **Docker Resources** ระบบจะเชื่อมต่อไปยังเครื่องหรือคลัสเตอร์นั้นทันทีโดยอัตโนมัติ (สามารถสั่ง `Start` / `Stop` / `Restart` / `Remove`, ดู Container Logs, จัดการ Images, Volumes, Networks หรือดู **Kubernetes Namespaces** สำหรับคลัสเตอร์ Kubernetes ได้ในหน้าเดียว)

#### 5.8.2 ตารางจัดการ Environments (`/endpoints`)
- **ค้นหาและกรอง:** ค้นหาด้วยชื่อ (`Name`), `URL` หรือชื่อกลุ่ม พร้อมตัวกรองแหล่งที่มา (`All Sources`, `Compose Seaport`, `Portainer.io`) และปุ่มกรองตามกลุ่ม (`All Groups`, `Production`, `UAT`, `DevOps`, `Unassigned`)
- **เรียงลำดับและเลือกหลายรายการ:** คลิกหัวตารางเพื่อเรียงตาม `Name`, `Type`, `URL`, `Group Name`, `Status` และติ๊กเลือกหลายแถวเพื่อลบพร้อมกันด้วยปุ่ม **`Remove`** *(หากเลือก Environment ที่ซิงค์มาจาก Portainer.io จะมีตัวเลือก `Also delete selected environments on remote Portainer.io server` ให้ลบที่ฝั่ง Portainer.io พร้อมกันด้วยได้)*
- **Live Ping & Inspector:** คลิกชื่อ Environment เพื่อดูแผงสรุปสถานะ (`Running/Stopped Containers`, `Stacks`, `Images/Volumes`, `CPU/RAM`, `Engine Version`) หรือกดไอคอนชีพจร (`Ping`) เพื่อเช็คสถานะการเชื่อมต่อสดและอัปเดต Snapshot

#### 5.8.3 การเพิ่ม Environment ใหม่ด้วย Quick Setup Wizard (2 ขั้นตอน)

![2-Step Environment Quick Setup Wizard & Per-Endpoint RBAC](assets/09-environment-quick-setup-wizard.jpg)

1. **Step 1 — Select Platform:** กด **`+ Add environment`** (หรือแท็บ **`Quick Setup Wizard`**) แล้วเลือกแพลตฟอร์มเป้าหมายจาก 6 รูปแบบ:
   - `Docker Standalone` / `Docker Swarm` / `Podman` / `Kubernetes` / `ACI`
   - หรือเลือก **`Portainer.io Sync`** เพื่อเชื่อมต่อและดึงรายการจาก Portainer Server เข้ามาในขั้นตอนเดียว
2. **Step 2 — Connect & Copy Command:** เลือกวิธีเชื่อมต่อจาก 4 การ์ด:
   - **`Seaport Agent (mTLS)`:** Agent ขาออก (`mTLS 1.3 + yamux`) ไม่ต้องเปิด Inbound Port — กด Connect ระบบจะสร้าง One-Time Join Token และแสดงคำสั่ง `install.sh` / `docker run` ให้ทันที
   - **`Portainer Agent` (`:9001`):** รองรับ `portainer/agent:2.21.5` บนพอร์ต `9001` สำหรับการย้ายผ่านจาก Portainer เดิม
   - **`API`:** เชื่อมตรงผ่าน Docker TCP / TLS (`tcp://host:2376`) สามารถอัปโหลด CA / Client Cert / Private Key PEM ซึ่งเข้ารหัสเก็บใน Envelope Vault (`AES-256-GCM`)
   - **`Socket`:** เชื่อมผ่าน Local Socket (`unix:///var/run/docker.sock` หรือ `npipe:////./pipe/docker_engine`)
   - สลับแท็บคำสั่งระหว่าง **`Linux & Windows WSL`** และ **`Windows WCS`** แล้วกด **`Copy command`**, กรอก `Name*` และ `Environment address*`, เปิด **`More settings`** เพื่อเลือก `Group`, `#tags`, `Public URL`, TLS หรือเลือก **`Also register onto Portainer.io Server`** จากนั้นกด **`Connect`** รายการที่เพิ่มใหม่จะแสดงในกล่อง **`New Environments`** ทางขวา

#### 5.8.4 การจัดระเบียบด้วย Groups และ Tags
- **แท็บ `Groups`:** ระบบสร้างกลุ่มพื้นฐานให้ 4 กลุ่ม (`Unassigned`, `Production`, `UAT`, `DevOps`) และสามารถสร้าง/แก้ไข/ลบกลุ่มเพิ่มเติมได้ (หากลบกลุ่มที่กำหนดเอง ระบบจะย้าย Environment ในกลุ่มนั้นกลับไป `Unassigned` อย่างปลอดภัย)
- **แท็บ `Tags`:** สร้างป้าย `#tag` (เช่น `#gpu`, `#ap-southeast-1`, `#pci`) เพื่อใช้ติดฉลากและคัดกรอง Environments ข้ามกลุ่ม

#### 5.8.5 การกำหนดสิทธิ์ราย Environment (`Manage access` — CWE-639 Guard)
คลิกลิงก์ **`Manage access`** ท้ายแถวของ Environment ใดๆ เพื่อจำกัดสิทธิ์ผู้ใช้รายบุคคล (ป้องกัน Cross-Tenant / Endpoint IDOR ตามมาตรฐาน CWE-639):

| บทบาท (`Role`) | ดูรายการ & Inspect Logs | Start/Stop คอนเทนเนอร์, Pull Image, Network | แก้ไข / ลบ Environment & กำหนด Access |
| :--- | :---: | :---: | :---: |
| **Environment Administrator** (`endpoint_admin`) | ✅ | ✅ | ✅ |
| **Operator** (`operator`) | ✅ | ✅ | ❌ |
| **Helpdesk** (`helpdesk`) | ✅ | ❌ | ❌ |
| **Read-only** (`read_only`) | ✅ | ❌ | ❌ |

*(หมายเหตุ: หากไม่กำหนดรายการใน `Manage access` เลย ระบบจะสืบทอดสิทธิ์ Casbin RBAC ระดับ Organization ตามปกติ แต่หากมีรายชื่ออย่างน้อย 1 คน ผู้ใช้ทั่วไปที่ไม่มีรายชื่อจะถูกปฏิเสธด้วย `403 Forbidden` ทันที)*

---

### 5.9 การเชื่อมต่อ ซิงค์ Environments แบบ 2 ทาง และย้าย Stack จาก Portainer.io เดิม

![Portainer.io Bridge & Zero-Downtime Migration](assets/06-portainer-migration-bridge.jpg)

1. **เชื่อมต่อและซิงค์ Environments แบบ 2 ทาง:**
   - เข้าเมนู **Portainer Bridge** กรอกชื่อ, URL ของ Portainer Server เดิม (เช่น `https://10.0.1.20:9443`) และ Access Token (`X-API-Key` จาก Portainer Account Settings) แล้วกด **Link Portainer Server**
   - กด **`Sync Environments to /endpoints`** (หรือกด **`Sync from Portainer.io`** ในหน้า `/endpoints`) เพื่อนำเข้า `Endpoint Groups`, `Tags` และ `Environments` ทั้งหมดจาก Portainer เข้ามาบริหารจัดการรวมศูนย์ใน `/endpoints` โดยอัตโนมัติ (รันซ้ำได้แบบ Idempotent)
   - เมื่อแก้ไข `Name`, `URL`, `Group` หรือ `Tags` ของ Environment ที่มาจาก Portainer ใน Compose Seaport สามารถติ๊ก **`Sync changes back to Portainer.io`** เพื่อส่งอัปเดตกลับไปยัง `PUT /api/endpoints/{id}` บน Portainer Server ได้ทันที
   - สามารถสั่ง Start / Stop / Restart / Remove คอนเทนเนอร์, ดู Logs, Pull Image, สร้าง Volume/Network หรือดู Kubernetes Namespaces ผ่าน API Proxy ของ Portainer ได้โดยตรงจากหน้า **Docker Resources**
2. **Dry-Run Readiness Audit & File-First Takeover (ไม่หยุดคอนเทนเนอร์):**
   - ในหน้า **Portainer Bridge** กดปุ่ม **`Dry-Run Audit`** บน Stack ที่ต้องการย้าย เพื่อตรวจสอบ Relative Bind Mounts (`./data`), External Networks และ Swarm Mode พร้อมรับคะแนนความพร้อม `0–100`
   - กด **`Guided File-First Takeover`** เพื่อเขียน `compose.yaml` และ `.env` ลง `/opt/stacks/<project>/<stack>/` ผ่าน Host Agent และรับช่วงต่อความเป็นเจ้าของ `com.docker.compose.project` ทันที **โดยไม่หยุดคอนเทนเนอร์ที่กำลังให้บริการลูกค้า**

### 5.10 Templates & Governance
- **Templates:** ติดตั้งแอปยอดนิยมในคลิกเดียว (PostgreSQL 16, Redis 7, Uptime Kuma, MinIO S3, Gitea) หรือนำเข้า Portainer App Templates v3 JSON โดยระบบสุ่มรหัสผ่าน `${password:32}` และคีย์ความปลอดภัยให้อัตโนมัติ
- **Governance & Settings:** ตรวจสอบ **Immutable Audit Logs** (ดู YAML Diff ก่อน-หลังทุกการแก้ไข), เพิ่มช่องทางแจ้งเตือน Slack/Discord/Telegram (ผ่าน SSRF Guard) และเตรียมคำสั่ง **Zero-Interrupt Self-Upgrade** (`seaport-upgrader`)

---

## บทที่ 6: การดูแลรักษาและการแก้ไขปัญหาที่พบบ่อย (Runbook & Troubleshooting)

### 6.1 คำสั่งตรวจสอบสุขภาพระบบเบื้องต้นบน Ubuntu 26.04

```bash
# ตรวจสอบสถานะ API และ Docker Engine API Negotiation
curl -fsS http://127.0.0.1:8080/api/v1/health

# ทดสอบ SPA Route /endpoints และตรวจสอบ Endpoint Groups (ต้องแนบ JWT Token)
curl -I http://127.0.0.1:8080/endpoints
curl -fsS -H "Authorization: Bearer <JWT_TOKEN>" http://127.0.0.1:8080/api/v1/endpoint-groups
curl -fsS -H "Authorization: Bearer <JWT_TOKEN>" http://127.0.0.1:8080/api/v1/endpoints

# ดู Log ของ Control Plane (Docker Compose)
docker compose -f /opt/compose-seaport/deploy/single-node/compose.yaml logs -f seaport

# ดู Log ของ Control Plane (Systemd Bare-Metal)
sudo journalctl -u seaport -f

# ดูการใช้หน่วยความจำจริงของ Control Plane
docker stats --no-stream compose-seaport
```

### 6.2 ปัญหาที่พบบ่อยและวิธีแก้ไข

| อาการที่พบ | สาเหตุที่เป็นไปได้ | วิธีแก้ไข |
| :--- | :--- | :--- |
| คอนเทนเนอร์ `seaport` ไม่เริ่มทำงานและแจ้ง `SEAPORT_MASTER_KEK is required` | รันด้วย `SEAPORT_ENV=production` โดยยังไม่ได้ตั้งค่าคีย์ 32 ไบต์ | สร้างคีย์ด้วย `openssl rand -hex 32` แล้วใส่ใน `.env` หรือ `/etc/seaport/seaport.env` |
| เชื่อมต่อ Portainer.io หรือ Webhook ในวง LAN แล้วถูกบล็อก | SSRF Guard บล็อก Private IP (`10.x`, `172.x`, `192.168.x`, `127.x`) เป็นค่าเริ่มต้น | ตั้งค่า `SEAPORT_ALLOW_PRIVATE_URLS=true` ในไฟล์ `.env` ของ Control Plane แล้วรีสตาร์ท |
| `seaport-agent` เชื่อมต่อ Tunnel Hub `:8443` ไม่ติด | Firewall บนฝั่ง Control Plane ยังไม่เปิด TCP `8443` หรือระบุ `SEAPORT_TUNNEL_ADDR` ผิด | เปิด `sudo ufw allow 8443/tcp` บนเครื่อง Zone 1 และตรวจสอบว่า `SEAPORT_TUNNEL_ADDR` ชี้ไป `host:8443` ที่เข้าถึงได้จาก Agent |
| สั่ง `Deploy / Up` แล้วไม่พบ `seaport-compose` | รันแบบ Bare-Metal แล้วไม่ได้นำไบนารี `seaport-compose` ไว้ใน `$PATH` | คัดลอก `seaport-compose` ไปที่ `/usr/local/bin/seaport-compose` หรือระบุผ่าน `SEAPORT_COMPOSE_RUNNER` |
| ซิงค์ Environments จาก Portainer.io แล้วขึ้น `0` หรือ `401 Unauthorized` | `X-API-Key` หมดอายุ/สิทธิ์ไม่พอ หรือไม่ได้เปิดอนุญาต Private URL | ตรวจสอบ Token จาก Account Settings บน Portainer และตั้งค่า `SEAPORT_ALLOW_PRIVATE_URLS=true` |
| เชื่อม Docker API แบบ TLS (`:2376`) ใน `/endpoints` แล้วสถานะเป็น `offline` | Certificate CN/SAN ไม่ตรงกับ Host หรือยังไม่ได้แนบ CA PEM | ตรวจสอบ CA/Client Cert/Key PEM ใน **More settings** หรือเปิด **Skip TLS server verification** ชั่วคราว |
| ต้องการอัปเกรด Compose Seaport โดยไม่ให้แอปผู้ใช้หยุดชะงัก | ต้องการ Recreate เฉพาะบริการ Control Plane | ใช้ `seaport-upgrader -compose /opt/compose-seaport/deploy/single-node/compose.yaml -tag latest` (ล็อกด้วย `flock` และอัปเดตเฉพาะ `seaport` พร้อมตรวจ `/api/v1/health` อัตโนมัติ) |

### 6.3 การทดสอบกู้คืนข้อมูล Backup (Restic + Logical Dump)

```bash
# ใส่รหัสของ repository และกุญแจ S3 (ค่าเดียวกับที่ตั้งใน Backup Policy)
export RESTIC_PASSWORD='<repository password>' AWS_ACCESS_KEY_ID='<S3 access key>' AWS_SECRET_ACCESS_KEY='<S3 secret key>'

# ตรวจสอบรายการ Snapshot บน S3
restic -r s3:https://s3.example.com/seaport-backups snapshots

# ทดสอบกู้คืนไฟล์ Stack มายังโฟลเดอร์ชั่วคราว
restic -r s3:https://s3.example.com/seaport-backups restore latest --target /tmp/restore-verify

# กู้คืนฐานข้อมูล PostgreSQL จาก Logical Dump
docker exec -i <postgres-container> pg_restore -U seaport -d app --clean --if-exists < /tmp/restore-verify/prod.dump
```

---

## 7. ฟีเจอร์ Day-2 Operations เพิ่มเติมใน Compose Seaport v1.1

1. **Private Container Registries (`/registries`) + Authenticated Pulls:**
   - รองรับ Docker Hub, GHCR, Harbor, GitLab Registry, AWS ECR และ Custom OCI v2 พร้อมเข้ารหัสรหัสผ่าน/PAT ด้วย AES-256-GCM Vault (`POST /api/v1/registries/{id}/test` เพื่อทดสอบการเชื่อมต่อและ Bearer Auth)
   - เมื่อสั่ง Pull อิมเมจจากแท็บ **Docker Resources -> Images** ระบบจะแนบ credentials ของ Registry ที่ตรงกับโฮสต์ให้โดยอัตโนมัติ
2. **Container Inspect, Live Stats (3s) และ Prune Unused:**
   - ในหน้า **Docker Resources** สามารถกดปุ่ม **Stats** (รีเฟรชอัตโนมัติทุก 3 วินาที), **Inspect JSON** (คัดลอกโครงสร้าง Config/Mounts/Network ได้ทันที) และ **Prune Unused** สำหรับลบ Containers, Images, Volumes หรือ Networks ที่ไม่ใช้งานในคลิกเดียว
3. **Zone 3 Dedicated Build Agent (`seaport-builder`) & Deployment History:**
   - โหนด `seaport-builder` ใน `deploy/production-cluster/compose.build-node.yaml` รองรับการเชื่อมต่อ Outbound mTLS + yamux ด้วย `SEAPORT_CONTROL_URL` + `SEAPORT_JOIN_TOKEN`
   - ในแท็บ **Deployments & Builds** ของหน้า **Stacks & IDE** สามารถสั่ง Build ผ่าน `Dockerfile (buildx)`, `Railpack` หรือ `Compose Build` พร้อมทำ Trivy/Grype CVE Scan และดูประวัติ Deployments + Logs ย้อนหลังได้ทั้งหมด
4. **Automated Backup Cron Scheduler & GitOps Sync/Delete:**
   - Control Plane รัน Cron Scheduler อัตโนมัติทุกนาทีตามตาราง `schedule_cron` ใน **Nodes & Backups** และลบ Policy ได้อย่างปลอดภัย
   - ในหน้า **Projects & PaaS -> GitOps Webhooks** สามารถกด **Sync** เพื่อ Clone/Pull โค้ดจาก Repository และเขียนไฟล์ Compose ที่อนุญาตเข้าสู่ `/opt/stacks` ผ่าน `os.OpenRoot` ได้ทันทีโดยไม่ต้องรอ Webhook

---

## 8. ฟีเจอร์ Enterprise & AI Operations เพิ่มเติมใน Compose Seaport v1.2

![GitOps Webhooks, Zone 3 Build Agent & K3s Multi-Doc Apply](assets/14-kubernetes-and-gitops-cicd-pipeline.jpg)

1. **Native Kubernetes / K3s Workload Management (`/endpoints` -> `/resources`):**
   - รองรับทั้ง **Direct Kubernetes API (`kubernetes_api`)** ที่เก็บ TLS certs ใน Envelope Vault และ **Portainer Kubernetes Proxy**
   - ในหน้า **Docker / K8s Resources** เมื่อเลือก Endpoint ประเภท Kubernetes/K3s สามารถสลับแท็บ **Pods**, **Deployments**, **Namespaces**, กรองตาม Namespace, ดู **Pod Logs** แบบ Redacted และสั่ง **Restart / Delete Pod** ได้ทันที
2. **Docker Events Feed, Host Log-Driver Audit และ Container Archive Upload:**
   - แท็บ **Events** ในหน้า **Docker Resources** แสดงเหตุการณ์ของ Docker Engine ย้อนหลัง 60 นาทีล่าสุดแบบเรียลไทม์ (`GET /api/v1/resources/events`)
   - แท็บ **Host Audit** ตรวจสอบ Host Summary และ Log-Driver / `max-size` ของทุก Container เพื่อป้องกันปัญหาดิสก์เต็มจาก Unbounded JSON-File Logs (`GET /api/v1/resources/host-audit`)
   - ใน **Archive File Browser** สามารถอัปโหลด/เขียนไฟล์คอนฟิกเข้าสู่โฟลเดอร์ของ Container ผ่าน `POST /api/v1/resources/containers/{id}/files` พร้อมตรวจสอบชื่อไฟล์ป้องกัน Path Traversal
3. **AI-Assisted Failure Diagnostics พร้อม Privacy Secret Redaction:**
   - ตั้งค่า **AI-Assisted Failure Diagnostics** ในหน้า **Governance & Settings** เพื่อเลือกโหมด **Deterministic Only (Offline)**, **Ollama (Local / Private LAN)** หรือ **OpenAI-Compatible API** โดยเก็บ API Key ใน AES-256-GCM Envelope Vault
   - ปุ่ม **Smart Diagnose** ในหน้า **Stacks & IDE** และ **Diagnose Logs** ในหน้า **Docker Resources** จะตรวจจับ Signature ความผิดพลาดอัตโนมัติ (เช่น `OOMKilled` Exit 137, Port Conflict, Pull Error, `:latest` tag, Missing Healthcheck) พร้อม **Redact ความลับทั้งหมดจาก Vault ก่อนส่งออกไปยัง LLM ภายนอกเสมอ** และยังคงให้ผลวิเคราะห์ Deterministic ครบถ้วนแม้ LLM ออฟไลน์

---

## 9. ฟีเจอร์ FinOps, Geo-Failover Proxy และ OpenTofu IaC ใน Compose Seaport v1.3

![Fleet Bulk Operations, FIFO Queue, Quotas & 30-Day FinOps](assets/13-fleet-bulk-ops-and-quotas-finops.jpg)

1. **FinOps 30-Day Telemetry History & Right-Sizing Advisor (`/nodes` -> `/api/v1/finops/recommendations`):**
   - ระบบเก็บประวัติ Cgroups v2 และ Disk Telemetry ของทุกโหนดไว้ในฐานข้อมูลย้อนหลัง 30 วัน (`GET /api/v1/nodes/{id}/telemetry/history?days=30`) พร้อม Sampler อัตโนมัติทุก 5 นาทีสำหรับโหนดที่ออนไลน์
   - คำนวณ P50/P95/Max Memory, Peak CPU CFS Throttling และ Shmem Ratio เพื่อแนะนำการ `scale_up`, `downsize` หรือ `right_sized` พร้อมประเมินค่าใช้จ่ายที่ประหยัดได้ต่อเดือน และปุ่ม Copy ค่า `deploy.resources.limits.memory` สำหรับไฟล์ Compose
2. **Prometheus Native Metrics Endpoint (`GET /api/v1/metrics`):**
   - ส่งออก Metrics ในรูปแบบ Prometheus OpenMetrics (`seaport_nodes_total`, `seaport_nodes_online`, `seaport_stacks_total`, `seaport_jobs_total`, `seaport_node_memory_actual_bytes`, `seaport_node_shmem_ratio_pct`, `seaport_node_cfs_throttle_pct`) โดยจำกัดสิทธิ์เฉพาะ `superadmin` หรือ `org_admin`
3. **Multi-Region Geo-Routing & Active Health-Check Failover Proxy (`/projects`):**
   - ฟอร์ม **Reverse Proxy & Auto-TLS** รองรับ **Geo Region**, **Load Balancing Policy** (`first`, `round_robin`, `least_conn`), **Active Health Probe Path** (เช่น `/healthz`) และ **Failover Upstreams** ทั้งบน Caddy v2 Admin JSON และ Traefik v3 Dynamic YAML
4. **Kubernetes Deployment Scaling (`/resources`):**
   - ในแท็บ **Deployments** ของ Endpoint ประเภท Kubernetes/K3s สามารถปรับจำนวน **Replicas (0–100)** แบบ Live ผ่าน `PATCH /api/v1/endpoints/{id}/k8s/deployments/{namespace}/{name}/scale` ได้ทันทีทั้งโหมด Direct K8s API และ Portainer Proxy
5. **OpenTofu / Terraform HCL Exporter (`/settings` -> `/api/v1/iac/export`):**
   - ส่งออกโครงสร้าง Organization, Projects, Environments, Endpoints, Registries และ Geo-Failover Proxy Routes เป็นไฟล์ `.tf` พร้อมใช้งาน **โดยแทนที่ความลับด้วย Sensitive Variables (`var.*`) อัตโนมัติ ไม่ส่งออก Secret จาก Vault เป็นตัวอักษรปกติ**

---

## 10. ฟีเจอร์ Governance, Automation Tokens และ Revision History ใน Compose Seaport v1.4

1. **Scoped Personal Access Tokens (`spt_pat_`) (`/settings` -> `/api/v1/tokens`):**
   - ออก API Token สำหรับ CI/CD, Prometheus Scraper และ OpenTofu พร้อมเลือก Scope ได้ 3 ระดับ: `full`, `read_only` (อ่านได้อย่างเดียว), และ `metrics_only` (เข้าถึงเฉพาะ `GET /api/v1/metrics` และ `/api/v1/health`) โดยเก็บเฉพาะ SHA-256 Hash ในฐานข้อมูล และแสดง Plaintext Token เพียงครั้งเดียวตอนสร้าง
2. **Stack Compose Revision History & 1-Click Rollback (`/stacks` -> Tab `Revisions`):**
   - ทุกครั้งที่สร้างหรือบันทึก Stack ระบบจะเก็บ Snapshot พร้อมเข้ารหัส `.env` ใน Envelope Vault สูงสุด 50 เวอร์ชัน และกด **Restore Revision** เพื่อย้อนกลับไปยังเวอร์ชันก่อนหน้าผ่าน `os.OpenRoot` ได้ในคลิกเดียว
3. **Self-Service Password Change, Admin User Delete & Notification Ping (`/settings`):**
   - ผู้ใช้งานเปลี่ยนรหัสผ่านเองได้ผ่าน **Account Security — Change My Password** (`POST /api/v1/auth/change-password`)
   - Superadmin ลบผู้ใช้ส่วนเกินอย่างปลอดภัย (ระบบป้องกันการลบตัวเองและ Superadmin คนสุดท้าย) และกดปุ่ม **Test** บน Notification Channel เพื่อทดสอบส่ง Webhook ทันที
4. **Immutable Audit Filter & Safe CSV Export (`/settings`):**
   - กรอง Audit Logs ตาม Action และกด **Export CSV** (`GET /api/v1/audit?format=csv`) ซึ่งมีเกราะป้องกัน CSV Formula Injection อัตโนมัติ

---

## 11. ฟีเจอร์ Security Hardening, Custom Blueprints และ DR Runbooks ใน Compose Seaport v1.5

1. **OWASP HTTP Security Headers & Login Brute-Force Rate Limiter:**
   - ทุก HTTP Response แนบ `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy`, `Permissions-Policy`, `Cross-Origin-Opener-Policy` และ `Strict-Transport-Security` (เมื่อเชื่อมผ่าน HTTPS)
   - `/api/v1/auth/login` จำกัดการล็อกอินผิดพลาด 10 ครั้งต่อ 5 นาทีต่อ IP/Email (ตอบกลับ `HTTP 429` พร้อม `Retry-After`)
2. **Persistent Custom App Blueprints Library (`/templates` -> `/api/v1/templates/custom`):**
   - บันทึก YAML Blueprint ใช้ซ้ำภายใน Organization (ดึงตัวแปร `${VAR:-default}` ให้อัตโนมัติและตรวจสอบ Bind-Mount Security ก่อนบันทึก) เพื่อนำมา Deploy ได้ทันที
3. **One-Click Job Retry & Disaster Recovery Restore Runbooks:**
   - งานที่ `failed` หรือ `cancelled` ใน Job Queue สามารถกด **Retry** (`POST /api/v1/jobs/{id}/retry`) เพื่อส่งกลับเข้าคิวได้ทันที
   - ในตาราง Backup Runs History สามารถกด **Restore Plan** (`GET /api/v1/backups/runs/{id}/restore-plan`) เพื่อสร้างคำสั่ง `restic restore` และ Logical DB Restore ลง `/tmp` อย่างปลอดภัยพร้อมคัดลอกใช้งานได้ทันที

---

## 12. ฟีเจอร์ Vault DEK Rotation, Node Maintenance และ K8s Apply ใน Compose Seaport v1.6

1. **Envelope Vault Tenant DEK Key Rotation (`/projects` -> `POST /api/v1/secrets/rotate-dek`):**
   - กดปุ่ม **Rotate DEK** เพื่อสร้าง 256-bit Tenant DEK ใหม่ภายใต้ Master KEK และเข้ารหัส Secrets ทั้งหมดขององค์กรซ้ำด้วย AES-256-GCM Nonce ใหม่โดยเพิ่ม `key_version` อัตโนมัติทันที
2. **Node Maintenance (Cordon / Resume) & Safe Decommission (`/nodes`):**
   - กด **Cordon** (`PUT /api/v1/nodes/{id}/maintenance`) เพื่อป้องกันการ Deploy ชั่วคราวระหว่างอัปเกรดโฮสต์ (ระบบคืน HTTP `409 Conflict` หากมีคำสั่ง Deploy) และลบโหนดที่ปลดระวางอย่างปลอดภัย (`DELETE /api/v1/nodes/{id}` โดยบล็อกหากยังมี Stack ผูกอยู่)
3. **Kubernetes Services Inspector & Multi-Doc YAML Apply (`/resources`):**
   - แท็บ **Services** แสดง Service Type, Cluster IP และ Port Mapping ของคลัสเตอร์ K3s/K8s (`GET /api/v1/endpoints/{id}/k8s/services`)
   - ปุ่ม **Apply YAML** (`POST /api/v1/endpoints/{id}/k8s/apply`) รองรับการสร้างและอัปเดต Manifest หลายเอกสารพร้อมกัน (`Namespace`, `ConfigMap`, `Service`, `Pod`, `Deployment`, `StatefulSet`, `Ingress`, `CronJob`)
4. **Global Quick Jump (`Ctrl+K` / `Cmd+K`):**
   - ค้นหาและกระโดดข้ามหน้า จัดการ Environment หรือเปิด Stack ใน Web IDE ได้ทันทีจากทุกหน้าด้วย `Ctrl+K`

---

## 13. ฟีเจอร์ใหม่ในเวอร์ชัน v1.7 (Promotion, Export Bundles & System Status)

1. **Cross-Environment Stack Promote / Clone (`/stacks`):**
   - กดปุ่ม **Promote / Clone** (`POST /api/v1/stacks/{id}/clone`) เพื่อคัดลอก Stack จาก Staging ไปยัง Production หรือข้ามโหนดปลายทาง (พร้อมบล็อกโหนดที่อยู่ในสถานะ `maintenance` ด้วย HTTP `409 Conflict` และตรวจ Quota)
   - ค่าเริ่มต้นจะไม่คัดลอกไฟล์ `.env` เพื่อป้องกัน Secrets รั่วข้าม Environment (ผู้ที่มีสิทธิ์ Write บน Stack ต้นทางสามารถเลือกเปิด `Copy .env secrets` ได้) และบันทึก Revision แรกพร้อม Audit Log อัตโนมัติ
2. **Portable Stack Export Bundle (`/stacks`):**
   - กด **Export** (`GET /api/v1/stacks/{id}/export`) เพื่อดาวน์โหลดไฟล์ `stack-<name>.json` โดยตัด `.env` ออกเป็นค่าเริ่มต้น (หรือส่งออกพร้อม `?include_env=true` เฉพาะผู้มีสิทธิ์ Write เพื่อนำไปสำรองหรือย้ายข้ามคลัสเตอร์)
3. **Revision Diff-vs-Current Viewer (`/stacks`):**
   - ในแท็บ **Revisions** สามารถกด **Diff vs Current Editor** เพื่อเปรียบเทียบบรรทัดต่อบรรทัด (`+` / `-`) ระหว่าง Revision ในอดีตกับ YAML ปัจจุบันใน Editor ก่อนกด Restore
4. **Control Plane Runtime & System Footprint (`/settings`):**
   - การ์ดแสดงสถานะระบบสำหรับผู้ดูแลระดับ `org_admin` / `superadmin` (`GET /api/v1/system/status`) แสดงเวอร์ชัน Go Runtime, Uptime, Heap/Sys Memory, Goroutines, Connected mTLS Agents และจำนวนเอนทิตีในฐานข้อมูลทั้งหมด

---

## 14. ฟีเจอร์ใหม่ในเวอร์ชัน v1.8 (Portable Import, Disk Drift Sync & Organization Quotas)

![File-First Host Disk Drift Detection & Portable Stack Bundles](assets/12-file-first-drift-and-portable-bundles.jpg)

1. **Round-Trip Portable Stack Bundle Import (`/stacks`):**
   - กดปุ่ม **Import Bundle** (`POST /api/v1/stacks/import`) เพื่อนำเข้าไฟล์ `stack-*.json` ที่ส่งออกไว้กลับเข้าสู่ Environment และโหนดที่ต้องการ พร้อมตรวจ RBAC Write, โควตาขององค์กร, `maintenance` Node Guard (`409 Conflict`), Compose Security Lint และตัวเลือก `Import .env secrets` (ปิดเป็นค่าเริ่มต้นเพื่อความปลอดภัย)
2. **File-First Host Disk Drift Detection & Sync (`/stacks`):**
   - กด **Check Drift** (`GET /api/v1/stacks/{id}/drift`) เพื่อตรวจสอบเปรียบเทียบแฮช SHA-256 ของ `compose.yaml` และ `.env` บนดิสก์โฮสต์กับ Revision ล่าสุดใน Control Plane (โดยไม่เปิดเผยค่า `.env` Plaintext ในผลลัพธ์ JSON) พร้อมดู Diff แบบบรรทัดต่อบรรทัด
   - หากมีการแก้ไขไฟล์โดยตรงผ่าน CLI บนโฮสต์สามารถกด **Sync Disk -> Revision** (`POST /api/v1/stacks/{id}/sync-disk`) เพื่อบันทึกสถานะบนดิสก์เข้า Revision ใหม่และ Audit Log ทันที
3. **Organization Resource Quotas & Utilization (`/projects`):**
   - แผงควบคุม **Organization Resource Quotas** (`GET/PUT /api/v1/orgs/{id}/quotas`) แสดงสัดส่วนการใช้งาน `Managed Stacks` เทียบกับขีดจำกัด (`utilization_pct%`) พร้อมจำนวน Projects, Environments, Nodes, Endpoints และ Secrets ขององค์กร และให้ผู้ดูแลระดับ `org_admin` / `superadmin` ปรับเพดาน `max_stacks` (`1–10000`) ได้ทันที

---

## 15. ฟีเจอร์ใหม่ในเวอร์ชัน v1.9 (Fleet Operations, Fleet Drift Audit & Safe Lifecycle)

1. **Bulk Fleet Stack Operations (`/stacks`):**
   - เลือกหลาย Stack พร้อมกันในรายการด้านซ้าย (หรือกด **Select All**) เพื่อสั่ง `pull`, `restart`, `rollout`, `up` หรือ `down` ในคำสั่งเดียวผ่าน `POST /api/v1/stacks/bulk-action` โดยระบบจะตรวจ RBAC deploy ต่อ Stack และข้ามโหนดที่ติดสถานะ `maintenance` อัตโนมัติพร้อมรายงานผลแยก `enqueued` / `skipped`
2. **Fleet-Wide File-First Drift Audit (`/dashboard`):**
   - การ์ด **File-First Fleet Drift Health** (`GET /api/v1/stacks/drift-summary`) สแกนตรวจสอบไฟล์ `compose.yaml` และ `.env` บนโฮสต์ของทุก Stack ที่ผู้ใช้มีสิทธิ์อ่าน เทียบกับ Revision ล่าสุด โดยสรุปจำนวน `Total / In Sync / Drifted / Unreachable` และคลิกกระโดดไปยัง Stack ที่มีการแก้ไขนอกระบบได้ทันที (ไม่เปิดเผย `.env` Plaintext)
3. **Safe Project & Environment Cleanup (`/projects`):**
   - รองรับการลบ Project และ Environment (`DELETE /api/v1/projects/{id}`, `DELETE /api/v1/environments/{id}`) เฉพาะ `org_admin` / `superadmin` พร้อมระบบป้องกัน HTTP `409 Conflict` หากยังมี Stack ใช้งานอยู่ข้างใน

---

## 16. ฟีเจอร์ใหม่ในเวอร์ชัน v2.0 (Security Posture Scorecard, Org Snapshot & Governance Controls)

![Security & Compliance Posture Scorecard + Envelope Vault Key Hierarchy](assets/11-security-posture-and-envelope-vault.jpg)

1. **Security & Compliance Posture Scorecard (`/settings`):**
   - เรียกตรวจความพร้อมด้านความปลอดภัยขององค์กร 8 หัวข้อรวม 100 คะแนน (`GET /api/v1/security/posture?org_id=...` -> เกรด `A–F`) ครอบคลุม Master KEK, HTTPS Public URL, OIDC SSO, Backup Policy Coverage, Node Health, API Token Expiry Hygiene, Compose Static Lint และ Tenant DEK พร้อมคำแนะนำแก้ไขจุดเสี่ยง
2. **Full-Org Sanitized Control-Plane Snapshot (`/settings`):**
   - กด **Download Org Snapshot (.json)** (`GET /api/v1/orgs/{id}/snapshot`) เพื่อส่งออกโครงสร้าง Organization, Projects, Environments, Nodes, Endpoints, Stacks YAML, Proxy Routes, Backup Schedules และ Secret Key Inventory เป็นไฟล์ `seaport-org-<slug>-snapshot.json` (ตัด `.env`, Webhook URL และ Vault Plaintext/Ciphertext ออก 100%)
3. **RBAC Role Binding Revocation & Alert Channel Pause/Resume (`/settings`):**
   - กดปุ่ม `×` บน Role Binding (`DELETE /api/v1/rbac/bindings/{id}`) เพื่อเพิกถอนสิทธิ์ผู้ใช้และ Reload Casbin ทันที และกดปุ่ม **Active / Paused** บนช่องแจ้งเตือน (`PATCH /api/v1/notifications/{id}`) เพื่อพักการส่ง Alert ชั่วคราวโดยไม่ต้องลบช่องทางทิ้ง

---

## 17. ระบบ UX/UI ระดับสากล & Interactive System Architecture Console (`/architecture`)

![System Design & Live Architecture Console (/architecture)](assets/10-system-design-architecture-console.jpg)
![Split-Screen Auth UX & Ctrl+K Command Palette](assets/15-split-screen-auth-and-command-palette.jpg)

1. **Interactive System Architecture Blueprint (`/architecture`):**
   - แสดงผังสด **3-Zone Hybrid Topology** (`Zone 1 Control Plane` ⇄ `Outbound mTLS + yamux :8443` ⇄ `Zone 2 & 3 Execution Plane`) พร้อมสลับดู 3 Lifecycle หลัก (`Zero-Downtime Rollout 4-Step`, `Outbound NAT-Safe mTLS Tunnel`, `Envelope Vault KEK → DEK`) และสำรวจ **10 หลักการ System Design** พร้อมตัวชี้วัดจริงของคลัสเตอร์
2. **4-Plane Sidebar Navigation & Segmented Context Header:**
   - จัดกลุ่มเมนูเป็น 4 Planes ชัดเจน (`Overview`, `Compute & Workloads`, `Delivery & Fleet`, `Governance`) พร้อม Responsive Mobile Drawer และ Breadcrumb Bar (`Org › Project › Environment`)
3. **Asymmetric Split-Screen Onboarding/Login & Keyboard-First Command Palette:**
   - หน้า Login & First-Run Setup Wizard ออกแบบเป็น Split-Screen พร้อมสรุปคุณสมบัติสถาปัตยกรรมฝั่งซ้าย และกล่อง **Quick Jump (`Ctrl+K`)** รองรับการนำทางด้วยคีย์บอร์ด (`ArrowUp`/`ArrowDown`/`Home`/`End`/`Enter`) ทั้งภาษาอังกฤษและภาษาไทย (EN/TH)

---

## 18. ระบบประสิทธิภาพสูงสุดและ UX/UI ระดับสากลใน Compose Seaport v2.1

![Compose Seaport v2.1 Full-Stack Performance Architecture](assets/16-v21-performance-architecture.jpg)

1. **Backend & Database Performance Engine:**
   - เพิ่ม **12 Secondary Indexes** (`008_v21_performance_indexes.sql`), ปรับ SQLite WAL (`temp_store=MEMORY`, `cache_size=-16000`) และแก้ลำดับคิว FIFO เป็น `ORDER BY created_at ASC, id ASC` (UUIDv7)
   - เพิ่ม `gzipMiddleware` (`gzip.BestSpeed`) ที่บายพาส WebSocket/SSE/`/logs`/`/terminal`, `Cache-Control: public, max-age=31536000, immutable` บน `/assets/*`, O(1) `userOrgs` RBAC cache และ `POST /api/v1/endpoints/ping-all` แบบ 6-worker parallel
2. **Frontend Bundle & Sub-Second UX Primitives:**
   - ทำ Route-Level `React.lazy` Splitting + Hover Prefetch และ CSS Splitting ทำให้ initial JS ลดลงเหลือ `323.65 kB` (`99.13 kB` gzip) และ CSS เหลือ `71.01 kB` (`11.03 kB` gzip)
   - แทนที่ `window.confirm()` ทั้งหมด 25 จุดด้วย `<ConfirmDialog />` + `<ToastProvider />`, เพิ่ม Skeleton Loaders, `useDebouncedValue(..., 250)`, และคีย์ลัดสากล (`Ctrl+K`, `/`, `?`, `G + <key>`, `Ctrl+S`, `Esc`)
3. **Stacks Web IDE v2.1, Sticky Inspector & Governance Console:**
   - ![Stacks Web IDE v2.1 & Sticky Container Inspector](assets/17-stacks-ide-and-container-inspector.jpg)
   - ![Keyboard-First UX & 5-Tab Governance Console](assets/18-keyboard-first-ux-and-governance-console.jpg)
   - แบ่ง `Projects & PaaS` เป็น 4 sub-tabs, แบ่ง `Governance & Settings` เป็น 5 sub-tabs พร้อม `maskWebhookURL`, และเพิ่ม Sticky Container Inspector บน `/resources` พร้อม Virtualized Stream Filter (`all | stdout | stderr | system`) + Copy / `.log` export






