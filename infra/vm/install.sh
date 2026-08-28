#!/usr/bin/env bash
#
# Builds and installs the arena from the source in /tmp/arena-src.
#
# Separate from startup.sh because this is the slow part — a Rust release build
# and a Python virtualenv — and a reboot should not repeat it.
set -euo pipefail

SRC=/tmp/arena-src
log() { printf '\n\033[1m==> %s\033[0m\n' "$*"; }

[ -d "$SRC" ] || { echo "no source at $SRC; run the deploy script"; exit 1; }

# Toolchains, installed once.
if ! [ -x /usr/local/go/bin/go ]; then
  log "Installing Go"
  curl -sSL https://go.dev/dl/go1.23.5.linux-amd64.tar.gz -o /tmp/go.tgz
  rm -rf /usr/local/go && tar -C /usr/local -xzf /tmp/go.tgz && rm /tmp/go.tgz
fi
export PATH=/usr/local/go/bin:/root/.cargo/bin:$PATH

if ! command -v cargo >/dev/null 2>&1; then
  log "Installing Rust"
  curl -sSf https://sh.rustup.rs | sh -s -- -y --profile minimal
fi

if ! command -v node >/dev/null 2>&1; then
  log "Installing Node"
  curl -fsSL https://deb.nodesource.com/setup_22.x | bash -
  apt-get install -y -qq nodejs
fi

log "Building the engine"
cd "$SRC/engine" && cargo build --release

log "Building the platform"
cd "$SRC/platform" && go build -o "$SRC/arena-server" ./cmd/server
# The cache warmer, so a universe can be topped up on the machine that
# serves it rather than only on a laptop.
cd "$SRC/platform" && go build -o "$SRC/arena-warm" ./cmd/warm

log "Building the dashboard"
cd "$SRC/frontend" && npm ci --silent && npm run build

log "Installing"
systemctl stop arena-platform arena-agents arena-sandbox 2>/dev/null || true

install -d -o arena -g arena /opt/arena/bin /opt/arena/frontend
install -m 0755 "$SRC/arena-server" /opt/arena/bin/arena-server
install -m 0755 "$SRC/arena-warm" /opt/arena/bin/arena-warm
install -m 0755 "$SRC/engine/target/release/arena-engine" /opt/arena/bin/arena-engine
rm -rf /opt/arena/frontend && cp -r "$SRC/frontend/dist" /opt/arena/frontend
rm -rf /opt/arena/agents /opt/arena/sandbox /opt/arena/schemas /opt/arena/starters
cp -r "$SRC/agents" "$SRC/sandbox" "$SRC/schemas" "$SRC/starters" /opt/arena/

log "Building the Python environment"
# One virtualenv for both services. They share the SDK — the sandbox imports
# arena_agents so a forked decision can use it — and two environments would be
# two chances for them to disagree about which version of it.
python3 -m venv /opt/arena/agents/.venv
/opt/arena/agents/.venv/bin/pip install -q --upgrade pip
/opt/arena/agents/.venv/bin/pip install -q /opt/arena/agents
/opt/arena/agents/.venv/bin/pip install -q -r /opt/arena/sandbox/requirements.txt

# Seed the historical data the ladder's duels read.
install -d -o arena -g arena /var/lib/arena/data
# Copied, never overwritten: a redeploy must not clobber history the platform
# has since refreshed, and must never touch the database sitting beside it.
cp -n "$SRC"/data/*.csv /var/lib/arena/data/ 2>/dev/null || true

chown -R arena:arena /opt/arena /var/lib/arena

log "Installing the services"
cp "$SRC"/infra/vm/arena-*.service /etc/systemd/system/
cp "$SRC"/infra/vm/Caddyfile /etc/caddy/Caddyfile
systemctl daemon-reload
systemctl enable --now arena-agents arena-sandbox
sleep 5
systemctl enable --now arena-platform
systemctl reload-or-restart caddy

log "Status"
systemctl --no-pager --lines=3 status arena-agents arena-sandbox arena-platform caddy || true
