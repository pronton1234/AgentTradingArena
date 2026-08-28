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
have git || { echo "git is not installed"; exit 1; }

# The upload is `git archive HEAD`, so anything uncommitted would be silently
# left behind — and the deployed site would not be the code you just looked at.
if ! git diff-index --quiet HEAD -- 2>/dev/null; then
  echo "There are uncommitted changes. Commit them first, or they will not deploy:"
  git status --short
  exit 1
fi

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

# Check it parses before sourcing it.
#
# This file is shell, so one unquoted value — an address like
# `Name <a@b>`, say — is a syntax error that silently abandons every secret
# after it. Sourcing a broken config used to leave the deploy running with an
# empty environment, which fails much later and looks like something else.
if ! bash -n "$config" 2>/dev/null; then
  echo "  $config has a shell syntax error:"
  bash -n "$config" 2>&1 | sed 's/^/    /'
  echo "  Values containing spaces or < > & ; must be quoted."
  exit 1
fi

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
# Optional. Absent, the site offers only the emailed sign-in link and charges
# nobody — both are coherent ways to run this, so a missing value is skipped
# rather than treated as a misconfiguration.
put_secret resend-api-key "${RESEND_API_KEY:-}"
put_secret arena-mail-from "${ARENA_MAIL_FROM:-}"
put_secret google-client-id "${GOOGLE_CLIENT_ID:-}"
put_secret google-client-secret "${GOOGLE_CLIENT_SECRET:-}"
put_secret stripe-secret-key "${STRIPE_SECRET_KEY:-}"
put_secret stripe-webhook-secret "${STRIPE_WEBHOOK_SECRET:-}"
put_secret stripe-price-pro "${STRIPE_PRICE_PRO:-}"
put_secret stripe-price-unlimited "${STRIPE_PRICE_UNLIMITED:-}"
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

log "Reserving a static address"
# Reserved before the VM exists so it can be attached at creation. Doing it
# afterwards means deleting and re-adding the access config, whose default name
# differs between images — a step that fails on some and not others.
region="${ZONE%-*}"
gcloud compute addresses describe arena-ip --region "$region" --project "$PROJECT_ID" >/dev/null 2>&1 ||
  gcloud compute addresses create arena-ip --region "$region" --project "$PROJECT_ID"
ip=$(gcloud compute addresses describe arena-ip --region "$region" \
  --format 'value(address)' --project "$PROJECT_ID")
echo "  $ip"

log "Creating the VM"
if ! gcloud compute instances describe "$INSTANCE" --zone "$ZONE" --project "$PROJECT_ID" >/dev/null 2>&1; then
  gcloud compute instances create "$INSTANCE" \
    --zone "$ZONE" --machine-type "$MACHINE" \
    --image-family debian-12 --image-project debian-cloud \
    --boot-disk-size "${DISK_GB}GB" --boot-disk-type pd-balanced \
    --service-account "$sa" \
    --scopes https://www.googleapis.com/auth/cloud-platform \
    --tags arena \
    --address "$ip" \
    --metadata-from-file startup-script=infra/vm/startup.sh \
    --metadata "arena-domain=${DOMAIN},arena-project=${PROJECT_ID}" \
    --project "$PROJECT_ID"
else
  echo "  $INSTANCE already exists; refreshing its startup script"
  gcloud compute instances add-metadata "$INSTANCE" --zone "$ZONE" \
    --metadata-from-file startup-script=infra/vm/startup.sh \
    --metadata "arena-domain=${DOMAIN},arena-project=${PROJECT_ID}" \
    --project "$PROJECT_ID"
  # Re-run it, so a changed startup script takes effect without a reboot.
  gcloud compute ssh "$INSTANCE" --zone "$ZONE" --project "$PROJECT_ID" \
    --command "sudo google_metadata_script_runner startup" || true
fi

log "Waiting for the machine to finish its first boot"
# apt, docker and caddy on a fresh Debian image take a few minutes, and
# install.sh needs all of them. Without this the first deploy fails on a
# missing compiler and looks like a broken script.
for i in $(seq 1 60); do
  if gcloud compute ssh "$INSTANCE" --zone "$ZONE" --project "$PROJECT_ID" \
       --command "test -f /var/lib/arena/.startup-done" >/dev/null 2>&1; then
    echo "  ready"
    break
  fi
  [ "$i" = 60 ] && { echo "  the machine never finished starting up; check:"; \
    echo "    gcloud compute ssh $INSTANCE --zone $ZONE --command 'sudo journalctl -u google-startup-scripts'"; exit 1; }
  sleep 10
done

log "Uploading the source"
# git archive rather than scp of the working tree: the tree carries 2GB of
# build output (engine/target, node_modules, .venv) that the VM rebuilds
# anyway, and it would also happily upload anything untracked sitting in it.
# This sends exactly what is committed.
bundle="$(mktemp -d)/arena-src.tar.gz"
git archive --format=tar.gz -o "$bundle" HEAD
echo "  $(du -h "$bundle" | cut -f1)"

# sudo, because install.sh builds in here as root and leaves root-owned
# output behind — the second deploy cannot clean up after the first otherwise.
gcloud compute ssh "$INSTANCE" --zone "$ZONE" --project "$PROJECT_ID" \
  --command "sudo rm -rf /tmp/arena-src && mkdir -p /tmp/arena-src/data"
gcloud compute scp --zone "$ZONE" --project "$PROJECT_ID" \
  "$bundle" "$INSTANCE:/tmp/arena-src.tar.gz"
gcloud compute ssh "$INSTANCE" --zone "$ZONE" --project "$PROJECT_ID" \
  --command "tar -xzf /tmp/arena-src.tar.gz -C /tmp/arena-src && rm /tmp/arena-src.tar.gz"

# The market data is not in git — it is fetched, and large — but the ladder's
# duels read it straight off disk, so it has to arrive somehow.
gcloud compute scp --zone "$ZONE" --project "$PROJECT_ID" \
  data/*.csv "$INSTANCE:/tmp/arena-src/data/"
rm -f "$bundle"

log "Building and starting (this takes about ten minutes the first time)"
# From the uploaded source: /opt/arena/bin/install.sh does not exist yet on a
# machine that has never been deployed to.
gcloud compute ssh "$INSTANCE" --zone "$ZONE" --project "$PROJECT_ID" \
  --command "sudo bash /tmp/arena-src/infra/vm/install.sh"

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
