#!/usr/bin/env bash
#
# Build and deploy the arena to Cloud Run.
#
# Not run as part of this project: deploying costs money and needs a billing
# account. It is here so the GCP story is reviewable rather than aspirational,
# and so the deployment is one command whenever someone does want it.
#
#   PROJECT_ID=my-project REGION=us-central1 ./infra/deploy.sh
#
set -euo pipefail

PROJECT_ID="${PROJECT_ID:?set PROJECT_ID}"
REGION="${REGION:-us-central1}"
REPO="${REPO:-arena}"
REGISTRY="${REGION}-docker.pkg.dev/${PROJECT_ID}/${REPO}"

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

log() { printf '\n\033[1m==> %s\033[0m\n' "$*"; }

log "Enabling the APIs this needs"
gcloud services enable \
  run.googleapis.com \
  artifactregistry.googleapis.com \
  secretmanager.googleapis.com \
  cloudbuild.googleapis.com \
  --project "$PROJECT_ID"

log "Creating the image repository if it does not exist"
gcloud artifacts repositories describe "$REPO" \
  --location "$REGION" --project "$PROJECT_ID" >/dev/null 2>&1 || \
gcloud artifacts repositories create "$REPO" \
  --repository-format=docker --location "$REGION" --project "$PROJECT_ID" \
  --description "Agent Trading Arena images"

log "Building images"
# One build context (the repository root) because the platform image needs both
# the Go and the Rust trees.
docker build -f infra/Dockerfile.platform -t "${REGISTRY}/platform:latest" .
docker build -f infra/Dockerfile.agents   -t "${REGISTRY}/agents:latest" .
docker build -f infra/Dockerfile.frontend -t "${REGISTRY}/frontend:latest" .

log "Pushing"
gcloud auth configure-docker "${REGION}-docker.pkg.dev" --quiet
docker push "${REGISTRY}/platform:latest"
docker push "${REGISTRY}/agents:latest"
docker push "${REGISTRY}/frontend:latest"

log "Checking secrets"
# Refuse to deploy with a missing secret rather than starting a service that
# will fail its first Kalshi call an hour later.
for secret in anthropic-api-key kalshi-api-key-id kalshi-private-key; do
  if ! gcloud secrets describe "$secret" --project "$PROJECT_ID" >/dev/null 2>&1; then
    cat >&2 <<MSG

  Secret '$secret' does not exist. Create it with:

    gcloud secrets create $secret --replication-policy=automatic --project $PROJECT_ID
    # then add a version — for the Kalshi key, from the file on your machine:
    gcloud secrets versions add kalshi-private-key --project $PROJECT_ID \\
      --data-file="\$HOME/.config/agent-trading-arena/kalshi_key.pem"

MSG
    exit 1
  fi
done

log "Deploying the agent service (internal ingress)"
gcloud run deploy arena-agents \
  --image "${REGISTRY}/agents:latest" \
  --region "$REGION" --project "$PROJECT_ID" \
  --ingress internal --no-allow-unauthenticated \
  --port 8100 --cpu 1 --memory 1Gi --min-instances 1 \
  --set-secrets "ANTHROPIC_API_KEY=anthropic-api-key:latest"

AGENTS_URL="$(gcloud run services describe arena-agents \
  --region "$REGION" --project "$PROJECT_ID" --format='value(status.url)')"
log "Agent service at ${AGENTS_URL}"

log "Deploying the platform"
# min=max=1 and CPU always allocated: the arena holds an exchange WebSocket and
# a live engine subprocess, so a second instance would run a second, divergent
# arena, and request-scoped CPU would stop it ticking between requests.
gcloud run deploy arena-platform \
  --image "${REGISTRY}/platform:latest" \
  --region "$REGION" --project "$PROJECT_ID" \
  --allow-unauthenticated \
  --port 8080 --cpu 2 --memory 2Gi \
  --min-instances 1 --max-instances 1 --no-cpu-throttling \
  --timeout 3600 \
  --set-env-vars "ARENA_AUTOSTART=1,ARENA_TICK_INTERVAL=30s,ARENA_SYMBOLS=BTC-USD\,ETH-USD\,AAPL,ARENA_AGENT_URL=${AGENTS_URL}" \
  --set-secrets "KALSHI_API_KEY_ID=kalshi-api-key-id:latest,/secrets/kalshi/key.pem=kalshi-private-key:latest" \
  --update-env-vars "KALSHI_PRIVATE_KEY_PATH=/secrets/kalshi/key.pem"

PLATFORM_URL="$(gcloud run services describe arena-platform \
  --region "$REGION" --project "$PROJECT_ID" --format='value(status.url)')"

log "Deploying the dashboard"
gcloud run deploy arena-frontend \
  --image "${REGISTRY}/frontend:latest" \
  --region "$REGION" --project "$PROJECT_ID" \
  --allow-unauthenticated --port 8080 --cpu 1 --memory 512Mi

FRONTEND_URL="$(gcloud run services describe arena-frontend \
  --region "$REGION" --project "$PROJECT_ID" --format='value(status.url)')"

log "Allowing the dashboard's origin through CORS"
gcloud run services update arena-platform \
  --region "$REGION" --project "$PROJECT_ID" \
  --update-env-vars "ARENA_CORS_ORIGINS=${FRONTEND_URL}"

cat <<SUMMARY

  platform  ${PLATFORM_URL}
  agents    ${AGENTS_URL}  (internal)
  dashboard ${FRONTEND_URL}

  The dashboard's nginx proxies /api and /ws to a host named "platform".
  On Cloud Run, point it at ${PLATFORM_URL} instead — edit infra/nginx.conf
  and redeploy the frontend, or put both behind one load balancer.

SUMMARY
