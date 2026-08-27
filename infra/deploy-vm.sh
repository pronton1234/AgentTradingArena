#!/usr/bin/env bash
#
# Deploy the arena to a single Google Compute Engine VM.
#
#   PROJECT_ID=my-project DOMAIN=agent-trading-arena.com ./infra/deploy-vm.sh
#
# Why a VM and not Cloud Run, which the earlier config assumed:
#
#   * The sandbox runs user code in containers. Cloud Run cannot start a
#     container from inside a container, so the component whose entire job is
#     isolation cannot run there at all.
#   * The platform's database is SQLite on local disk. Cloud Run's filesystem
#     is ephemeral, so every deploy would silently delete every account, agent,
#     rating and duel on the site.
#
# One VM with a persistent disk solves both without a rewrite. See infra/README.md
# for the Cloud Run variant and what it would cost to get there.
#
set -euo pipefail

PROJECT_ID="${PROJECT_ID:?set PROJECT_ID}"
DOMAIN="${DOMAIN:?set DOMAIN, e.g. agent-trading-arena.com}"
ZONE="${ZONE:-us-central1-a}"
INSTANCE="${INSTANCE:-arena}"
# 2 vCPU and 8GB: the sandbox holds four warm interpreters, the engine spikes
# on a long backtest, and the live arena runs continuously.
MACHINE="${MACHINE:-e2-standard-2}"
DISK_GB="${DISK_GB:-30}"

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

log() { printf '\n\033[1m==> %s\033[0m\n' "$*"; }
have() { command -v "$1" >/dev/null 2>&1; }

have gcloud || { echo "gcloud is not installed: https://cloud.google.com/sdk/docs/install"; exit 1; }

log "Enabling the APIs this needs"
gcloud services enable compute.googleapis.com secretmanager.googleapis.com \
  --project "$PROJECT_ID"

# --- secrets ---------------------------------------------------------------
#
# Read from the operator's own config file and stored in Secret Manager. They
# never enter an image, a script argument, or this repository.

log "Loading secrets into Secret Manager"
config="${ARENA_ENV_FILE:-$HOME/.config/agent-trading-arena/env}"
[ -f "$config" ] || { echo "no secrets file at $config"; exit 1; }
# shellcheck disable=SC1090
set -a; . "$config"; set +a

put_secret() {
  local name="$1" value="$2"
  [ -n "$value" ] || { echo "  skipping $name (not set)"; return; }
  if gcloud secrets describe "$name" --project "$PROJECT_ID" >/dev/null 2>&1; then
    printf '%s' "$value" | gcloud secrets versions add "$name" --data-file=- --project "$PROJECT_ID" >/dev/null
  else
    printf '%s' "$value" | gcloud secrets create "$name" --data-file=- --project "$PROJECT_ID" >/dev/null
  fi
  echo "  $name"
}

# Generated once and kept: rotating this makes every stored model key
# undecryptable, which is a worse outcome than a long-lived secret here.
if ! gcloud secrets describe arena-model-key-secret --project "$PROJECT_ID" >/dev/null 2>&1; then
  put_secret arena-model-key-secret "$(openssl rand -hex 32)"
fi
if ! gcloud secrets describe arena-sandbox-token --project "$PROJECT_ID" >/dev/null 2>&1; then
  put_secret arena-sandbox-token "$(openssl rand -hex 32)"
fi
put_secret anthropic-api-key "${ANTHROPIC_API_KEY:-}"
put_secret kalshi-api-key-id "${KALSHI_API_KEY_ID:-}"
[ -f "${KALSHI_PRIVATE_KEY_PATH:-/nonexistent}" ] &&
  put_secret kalshi-private-key "$(cat "$KALSHI_PRIVATE_KEY_PATH")"

# --- the machine -----------------------------------------------------------

log "Creating the service account"
sa="arena-vm@${PROJECT_ID}.iam.gserviceaccount.com"
gcloud iam service-accounts describe "$sa" --project "$PROJECT_ID" >/dev/null 2>&1 ||
  gcloud iam service-accounts create arena-vm --display-name "Agent Trading Arena VM" \
    --project "$PROJECT_ID"

# Read secrets, write logs. Nothing else — this machine runs strangers' code,
# and its credentials should be worth as little as possible if they leak.
for role in roles/secretmanager.secretAccessor roles/logging.logWriter; do
  gcloud projects add-iam-policy-binding "$PROJECT_ID" \
    --member "serviceAccount:$sa" --role "$role" --condition=None >/dev/null
done

log "Creating the firewall rules"
gcloud compute firewall-rules describe arena-web --project "$PROJECT_ID" >/dev/null 2>&1 ||
  gcloud compute firewall-rules create arena-web \
    --allow tcp:80,tcp:443 --target-tags arena --project "$PROJECT_ID" \
    --description "Public HTTP and HTTPS for the arena"

# Deliberately absent: any rule opening 8080, 8100 or 8200. Those services bind
# to loopback and are reached through Caddy, so an exposed port would be a way
# past TLS and past the front door.

log "Creating the VM"
if ! gcloud compute instances describe "$INSTANCE" --zone "$ZONE" --project "$PROJECT_ID" >/dev/null 2>&1; then
  gcloud compute instances create "$INSTANCE" \
    --zone "$ZONE" --machine-type "$MACHINE" \
    --image-family debian-12 --image-project debian-cloud \
    --boot-disk-size "${DISK_GB}GB" --boot-disk-type pd-balanced \
    --service-account "$sa" \
    --scopes https://www.googleapis.com/auth/cloud-platform \
    --tags arena \
    --metadata-from-file startup-script=infra/vm/startup.sh \
    --metadata "arena-domain=${DOMAIN},arena-project=${PROJECT_ID}" \
    --project "$PROJECT_ID"
else
  echo "  $INSTANCE already exists; updating its metadata"
  gcloud compute instances add-metadata "$INSTANCE" --zone "$ZONE" \
    --metadata-from-file startup-script=infra/vm/startup.sh \
    --metadata "arena-domain=${DOMAIN},arena-project=${PROJECT_ID}" \
    --project "$PROJECT_ID"
fi

log "Reserving a static address"
# Static, because the DNS records point at it and an ephemeral address changes
# on every stop.
gcloud compute addresses describe arena-ip --region "${ZONE%-*}" --project "$PROJECT_ID" >/dev/null 2>&1 ||
  gcloud compute addresses create arena-ip --region "${ZONE%-*}" --project "$PROJECT_ID"
ip=$(gcloud compute addresses describe arena-ip --region "${ZONE%-*}" \
  --format 'value(address)' --project "$PROJECT_ID")

current=$(gcloud compute instances describe "$INSTANCE" --zone "$ZONE" \
  --format 'value(networkInterfaces[0].accessConfigs[0].natIP)' --project "$PROJECT_ID")
if [ "$current" != "$ip" ]; then
  gcloud compute instances delete-access-config "$INSTANCE" --zone "$ZONE" \
    --access-config-name "external-nat" --project "$PROJECT_ID" || true
  gcloud compute instances add-access-config "$INSTANCE" --zone "$ZONE" \
    --access-config-name "external-nat" --address "$ip" --project "$PROJECT_ID"
fi

log "Uploading the source"
# rsync rather than a container image: the VM builds what it runs, so there is
# one artifact to reason about and no registry to keep in step.
ssh_run() {
  gcloud compute ssh "$INSTANCE" --zone "$ZONE" --project "$PROJECT_ID" --command "$1"
}

ssh_run "sudo rm -rf /tmp/arena-src && mkdir -p /tmp/arena-src/data"
gcloud compute scp --recurse --zone "$ZONE" --project "$PROJECT_ID" \
  agents engine platform sandbox frontend schemas scripts starters infra Makefile \
  "$INSTANCE:/tmp/arena-src/"

# The market data the ladder's duels read straight off disk. Uploaded rather
# than fetched on the VM because these files are already known-good here, and
# a duel against a half-downloaded history is worse than no duel.
gcloud compute scp --zone "$ZONE" --project "$PROJECT_ID" \
  data/*.csv "$INSTANCE:/tmp/arena-src/data/"

log "Building and starting"
gcloud compute ssh "$INSTANCE" --zone "$ZONE" --project "$PROJECT_ID" \
  --command "sudo /opt/arena/bin/install.sh"

cat <<DONE

  Deployed.

  Point these DNS records at the machine, then wait for them to propagate:

      A     ${DOMAIN}         ${ip}
      A     www.${DOMAIN}     ${ip}

  Caddy requests a certificate the first time somebody asks for the domain, so
  the site is HTTP-only until DNS resolves and then HTTPS without further
  action. Watch it happen with:

      gcloud compute ssh ${INSTANCE} --zone ${ZONE} --project ${PROJECT_ID} \\
        --command 'sudo journalctl -u caddy -f'

DONE
