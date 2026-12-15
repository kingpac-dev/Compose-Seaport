#!/usr/bin/env bash
set -euo pipefail

# Compose Seaport v1.5 — Ubuntu 26.04 LTS Automated Setup & Docker Hardening Script
# Usage:
#   sudo bash scripts/install-ubuntu-26.04.sh [--mode single-node|cluster-control-plane] [--public-url https://seaport.example.com] [--configure-ufw]

MODE="single-node"
PUBLIC_URL=""
CONFIGURE_UFW="false"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --mode)
      MODE="${2:-}"
      shift 2
      ;;
    --public-url)
      PUBLIC_URL="${2:-}"
      shift 2
      ;;
    --configure-ufw)
      CONFIGURE_UFW="true"
      shift
      ;;
    -h|--help)
      echo "Usage: sudo $0 [--mode single-node|cluster-control-plane] [--public-url https://host] [--configure-ufw]"
      exit 0
      ;;
    *)
      echo "Unknown argument: $1" >&2
      exit 1
      ;;
  esac
done

if [[ $EUID -ne 0 ]]; then
  echo "ERROR: Please run as root (use sudo)." >&2
  exit 1
fi

if [[ -f /etc/os-release ]]; then
  . /etc/os-release
  echo "==> Detected OS: ${PRETTY_NAME:-Ubuntu}"
  if [[ "${ID:-}" != "ubuntu" ]]; then
    echo "WARNING: This script is tuned for Ubuntu 26.04 LTS; detected ID=${ID:-unknown}."
  fi
fi

# 1. Verify Cgroups v2 (required for accurate memory.stat & cpu.stat telemetry)
if [[ -f /sys/fs/cgroup/cgroup.controllers ]]; then
  echo "==> Cgroups v2 verified: $(cat /sys/fs/cgroup/cgroup.controllers)"
else
  echo "WARNING: /sys/fs/cgroup/cgroup.controllers not found; Cgroups v2 telemetry may be limited."
fi

# 2. Install base utilities & backup tools (restic + rclone)
echo "==> Installing prerequisites (ca-certificates, curl, gnupg, openssl, restic, rclone)..."
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y -qq ca-certificates curl gnupg openssl ufw restic rclone

# 3. Install Docker Engine v29+ & Compose plugin using modern /etc/apt/keyrings/docker.asc
if ! command -v docker >/dev/null 2>&1; then
  echo "==> Installing Docker Engine from official Docker APT repository..."
  install -m 0755 -d /etc/apt/keyrings
  curl -fsSL https://download.docker.com/linux/ubuntu/gpg -o /etc/apt/keyrings/docker.asc
  chmod a+r /etc/apt/keyrings/docker.asc
  CODENAME="${VERSION_CODENAME:-resolute}"
  ARCH="$(dpkg --print-architecture)"
  cat >/etc/apt/sources.list.d/docker.list <<EOF
deb [arch=${ARCH} signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/ubuntu ${CODENAME} stable
EOF
  apt-get update -qq
  apt-get install -y -qq docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
  systemctl enable --now docker
else
  echo "==> Docker already installed: $(docker --version)"
fi

# 4. Harden /etc/docker/daemon.json (local log driver prevents unbounded json-file disk exhaustion)
if [[ ! -f /etc/docker/daemon.json ]]; then
  echo "==> Writing recommended /etc/docker/daemon.json (local log driver + live-restore)..."
  mkdir -p /etc/docker
  cat >/etc/docker/daemon.json <<'EOF'
{
  "log-driver": "local",
  "log-opts": {
    "max-size": "20m",
    "max-file": "5"
  },
  "live-restore": true
}
EOF
  systemctl reload docker || systemctl restart docker
fi

# 5. Prepare File-First /opt/stacks directory
mkdir -p /opt/stacks /var/lib/seaport
chmod 750 /opt/stacks /var/lib/seaport

# 6. Configure deployment .env (preserving existing secrets if re-run)
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

if [[ -z "${PUBLIC_URL}" ]]; then
  HOST_IP="$(hostname -I | awk '{print $1}')"
  PUBLIC_URL="http://${HOST_IP:-127.0.0.1}:8080"
fi

if [[ "${MODE}" == "cluster-control-plane" ]]; then
  TARGET_DIR="${REPO_ROOT}/deploy/production-cluster"
  COMPOSE_FILE="compose.control-plane.yaml"
else
  TARGET_DIR="${REPO_ROOT}/deploy/single-node"
  COMPOSE_FILE="compose.yaml"
fi

ENV_FILE="${TARGET_DIR}/.env"
if [[ ! -f "${ENV_FILE}" ]]; then
  KEK_HEX="$(openssl rand -hex 32)"
  JWT_B64="$(openssl rand -base64 48 | tr -d '\n')"
  if [[ "${MODE}" == "cluster-control-plane" ]]; then
    PG_PASS="$(openssl rand -hex 20)"
    cat >"${ENV_FILE}" <<EOF
POSTGRES_USER=seaport
POSTGRES_PASSWORD=${PG_PASS}
POSTGRES_DB=seaport
SEAPORT_MASTER_KEK=${KEK_HEX}
SEAPORT_JWT_SECRET=${JWT_B64}
SEAPORT_PUBLIC_URL=${PUBLIC_URL}
SEAPORT_ALLOW_PRIVATE_URLS=true
EOF
  else
    cat >"${ENV_FILE}" <<EOF
SEAPORT_MASTER_KEK=${KEK_HEX}
SEAPORT_JWT_SECRET=${JWT_B64}
SEAPORT_PUBLIC_URL=${PUBLIC_URL}
SEAPORT_ALLOW_PRIVATE_URLS=true
EOF
  fi
  chmod 600 "${ENV_FILE}"
  echo "==> Generated secure credentials in ${ENV_FILE} (back up SEAPORT_MASTER_KEK safely!)"
else
  echo "==> Preserving existing ${ENV_FILE}"
fi

# 7. Optional UFW Firewall Setup
if [[ "${CONFIGURE_UFW}" == "true" ]]; then
  echo "==> Configuring UFW firewall rules..."
  ufw allow OpenSSH
  ufw allow 80/tcp
  ufw allow 443/tcp
  ufw allow 8080/tcp
  ufw allow 8443/tcp
  ufw --force enable
fi

echo "==> Starting Compose Seaport (${MODE}) via Docker Compose..."
cd "${TARGET_DIR}"
docker compose -f "${COMPOSE_FILE}" up -d --build

echo ""
echo "=================================================================="
echo " Compose Seaport v1.5 is starting on Ubuntu 26.04 LTS!"
echo " Web UI / Setup Wizard : ${PUBLIC_URL}"
echo " Health Check          : curl -fsS http://127.0.0.1:8080/api/v1/health"
echo " Env Credentials File  : ${ENV_FILE}"
echo " File-First Stacks Dir : /opt/stacks"
echo "=================================================================="
