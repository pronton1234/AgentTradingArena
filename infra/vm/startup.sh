#!/usr/bin/env bash
#
# Runs on every boot. Installs what the machine needs and lays out the
# directories; the build itself is install.sh, so a reboot does not rebuild.
set -euo pipefail

metadata() {
  curl -sf -H "Metadata-Flavor: Google" \
    "http://metadata.google.internal/computeMetadata/v1/instance/attributes/$1" || true
}

DOMAIN="$(metadata arena-domain)"
PROJECT="$(metadata arena-project)"

export DEBIAN_FRONTEND=noninteractive

if ! command -v caddy >/dev/null 2>&1; then
  apt-get update -qq
  apt-get install -y -qq curl gnupg ca-certificates git build-essential pkg-config \
    libssl-dev cmake python3 python3-venv python3-dev sqlite3 jq

  # Docker, for the sandbox's per-decision containers.
  install -m 0755 -d /etc/apt/keyrings
  curl -fsSL https://download.docker.com/linux/debian/gpg |
    gpg --dearmor -o /etc/apt/keyrings/docker.gpg
  chmod a+r /etc/apt/keyrings/docker.gpg
  echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.gpg] \
https://download.docker.com/linux/debian $(. /etc/os-release && echo "$VERSION_CODENAME") stable" \
    > /etc/apt/sources.list.d/docker.list

  # Caddy, for TLS.
  curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/gpg.key' |
    gpg --dearmor -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg
  curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt' \
    > /etc/apt/sources.list.d/caddy-stable.list

  apt-get update -qq
  apt-get install -y -qq docker-ce docker-ce-cli containerd.io caddy
fi

# The user everything runs as. No login shell: nothing should be logging in as
# the account that runs strangers' code.
id -u arena >/dev/null 2>&1 || useradd --system --create-home --shell /usr/sbin/nologin arena
usermod -aG docker arena

install -d -o arena -g arena /opt/arena /var/lib/arena /var/lib/arena/data /etc/arena
install -d -o caddy -g caddy /var/log/caddy

# --- secrets ---------------------------------------------------------------
#
# Fetched at boot into files readable only by the service user. Not baked into
# an image, not in the instance metadata, not in this script.

fetch_secret() {
  gcloud secrets versions access latest --secret "$1" --project "$PROJECT" 2>/dev/null || true
}

umask 077
ANTHROPIC_API_KEY="$(fetch_secret anthropic-api-key)"
ARENA_MODEL_KEY_SECRET="$(fetch_secret arena-model-key-secret)"
ARENA_SANDBOX_TOKEN="$(fetch_secret arena-sandbox-token)"
KALSHI_API_KEY_ID="$(fetch_secret kalshi-api-key-id)"
KALSHI_PRIVATE_KEY="$(fetch_secret kalshi-private-key)"
RESEND_API_KEY="$(fetch_secret resend-api-key)"
ARENA_MAIL_FROM="$(fetch_secret arena-mail-from)"
GOOGLE_CLIENT_ID="$(fetch_secret google-client-id)"
GOOGLE_CLIENT_SECRET="$(fetch_secret google-client-secret)"
STRIPE_SECRET_KEY="$(fetch_secret stripe-secret-key)"
STRIPE_WEBHOOK_SECRET="$(fetch_secret stripe-webhook-secret)"
STRIPE_PRICE_PRO="$(fetch_secret stripe-price-pro)"
STRIPE_PRICE_UNLIMITED="$(fetch_secret stripe-price-unlimited)"

if [ -n "$KALSHI_PRIVATE_KEY" ]; then
  printf '%s' "$KALSHI_PRIVATE_KEY" > /etc/arena/kalshi_key.pem
  chown arena:arena /etc/arena/kalshi_key.pem
  chmod 600 /etc/arena/kalshi_key.pem
fi

cat > /etc/arena/platform.env <<ENV
ARENA_ADDR=:8080
ARENA_DATABASE_URL=sqlite:///var/lib/arena/data/arena.db
ARENA_DATA_DIR=/var/lib/arena/data
ARENA_FRONTEND_DIR=/opt/arena/frontend
ARENA_REPO_ROOT=/opt/arena
ARENA_ENGINE_PATH=/opt/arena/bin/arena-engine
ARENA_AGENT_URL=http://127.0.0.1:8100
ARENA_SANDBOX_URL=http://127.0.0.1:8200
ARENA_SELF_URL=http://127.0.0.1:8080
ARENA_AUTOSTART=1
ARENA_TICK_INTERVAL=30s
ARENA_SYMBOLS=BTC-USD,ETH-USD
ARENA_CORS_ORIGINS=https://${DOMAIN},https://www.${DOMAIN}
ARENA_PUBLIC_URL=https://${DOMAIN}
ARENA_MODEL_KEY_SECRET=${ARENA_MODEL_KEY_SECRET}
ARENA_SANDBOX_TOKEN=${ARENA_SANDBOX_TOKEN}
ANTHROPIC_API_KEY=${ANTHROPIC_API_KEY}
KALSHI_API_KEY_ID=${KALSHI_API_KEY_ID}
KALSHI_PRIVATE_KEY_PATH=/etc/arena/kalshi_key.pem
RESEND_API_KEY=${RESEND_API_KEY}
ARENA_MAIL_FROM=${ARENA_MAIL_FROM}
GOOGLE_CLIENT_ID=${GOOGLE_CLIENT_ID}
GOOGLE_CLIENT_SECRET=${GOOGLE_CLIENT_SECRET}
STRIPE_SECRET_KEY=${STRIPE_SECRET_KEY}
STRIPE_WEBHOOK_SECRET=${STRIPE_WEBHOOK_SECRET}
STRIPE_PRICE_PRO=${STRIPE_PRICE_PRO}
STRIPE_PRICE_UNLIMITED=${STRIPE_PRICE_UNLIMITED}
ENV

cat > /etc/arena/agents.env <<ENV
ANTHROPIC_API_KEY=${ANTHROPIC_API_KEY}
PYTHONPATH=/opt/arena/agents
ARENA_LOG_LEVEL=info
ENV

cat > /etc/arena/sandbox.env <<ENV
ARENA_SANDBOX_HOST=127.0.0.1
ARENA_SANDBOX_PORT=8200
ARENA_SANDBOX_WORKERS=4
ARENA_SANDBOX_TIMEOUT=15
ARENA_PLATFORM_BROKER_URL=http://127.0.0.1:8080/internal/llm/complete
ARENA_PLATFORM_HISTORY_URL=http://127.0.0.1:8080/internal/history
ARENA_SANDBOX_TOKEN=${ARENA_SANDBOX_TOKEN}
PYTHONPATH=/opt/arena/sandbox:/opt/arena/agents
ENV

cat > /etc/arena/caddy.env <<ENV
ARENA_DOMAIN=${DOMAIN}
ENV

chown arena:arena /etc/arena/platform.env /etc/arena/agents.env /etc/arena/sandbox.env
chmod 600 /etc/arena/platform.env /etc/arena/agents.env /etc/arena/sandbox.env
umask 022

# Caddy reads its domain from an environment file.
mkdir -p /etc/systemd/system/caddy.service.d
cat > /etc/systemd/system/caddy.service.d/override.conf <<'OVERRIDE'
[Service]
EnvironmentFile=/etc/arena/caddy.env
OVERRIDE

# The marker the deploy script waits on. Written last, so its presence means
# the packages and the secrets are both in place — install.sh needs docker, a
# compiler and a python3-venv, and on a fresh machine apt takes minutes.
touch /var/lib/arena/.startup-done
echo "startup complete"
