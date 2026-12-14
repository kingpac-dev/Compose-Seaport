#!/usr/bin/env sh
set -eu

# Compose Seaport Outbound Host Agent Linux Installer
# Usage: SEAPORT_CONTROL_URL=https://seaport.example.com SEAPORT_JOIN_TOKEN=spt_xxx SEAPORT_TUNNEL_ADDR=seaport.example.com:8443 ./install-agent.sh

CONTROL_URL="${SEAPORT_CONTROL_URL:?Set SEAPORT_CONTROL_URL}"
JOIN_TOKEN="${SEAPORT_JOIN_TOKEN:?Set SEAPORT_JOIN_TOKEN}"
TUNNEL_ADDR="${SEAPORT_TUNNEL_ADDR:?Set SEAPORT_TUNNEL_ADDR}"

mkdir -p /opt/stacks /var/lib/seaport-agent
chmod 750 /opt/stacks /var/lib/seaport-agent

cat <<EOF >/var/lib/seaport-agent/agent.env
SEAPORT_CONTROL_URL=${CONTROL_URL}
SEAPORT_JOIN_TOKEN=${JOIN_TOKEN}
SEAPORT_TUNNEL_ADDR=${TUNNEL_ADDR}
SEAPORT_STACKS_DIR=/opt/stacks
SEAPORT_AGENT_DATA_DIR=/var/lib/seaport-agent
SEAPORT_PROXY_DRIVER=caddy
EOF
chmod 600 /var/lib/seaport-agent/agent.env

echo "Compose Seaport Agent configured in /var/lib/seaport-agent/agent.env"
echo "Start with Docker: docker compose --env-file /var/lib/seaport-agent/agent.env -f deploy/production-cluster/compose.runtime-node.yaml up -d"
