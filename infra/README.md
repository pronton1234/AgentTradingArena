# Deploying

One command, once you have a GCP project with billing on:

```bash
PROJECT_ID=your-project DOMAIN=agent-trading-arena.com ./infra/deploy-vm.sh
```

It prints two DNS records to add. Caddy gets the certificate itself once they
resolve.

## Why a VM and not Cloud Run

The earlier plan said Cloud Run, and for the v1 platform that was right. Two
things changed since, and either one on its own rules it out.

**The sandbox starts containers.** Running a stranger's Python safely means
`docker run --network none --read-only --pids-limit …` per decision. Cloud Run
cannot start a container from inside a container, so the one component whose
entire job is isolation cannot run there.

**The database is SQLite on local disk.** Cloud Run's filesystem is ephemeral.
Every deploy, every restart, every instance replacement would silently delete
every account, every authored agent, every rating and every duel on the site.
That is not a degraded experience, it is data loss on a schedule.

A single VM with a persistent disk solves both without a rewrite. The
alternatives, for the record:

| | What it costs |
|---|---|
| **One VM** (chosen) | ~$50/month. SQLite on a real disk, Docker available, one machine to reason about. |
| Cloud Run + Litestream + a sandbox VM | Similar money, two deployment targets, and SQLite replication to get right. Worth revisiting if the platform ever needs more than one instance — but the live arena holds one exchange socket, so it cannot have more than one anyway. |
| Cloud Run + Cloud SQL + a sandbox VM | ~$75/month and a rewrite of the store layer, which is written against SQLite throughout. The right answer at a scale this is nowhere near. |

The old Cloud Run manifests are still here (`cloudrun-*.yaml`, `deploy.sh`) and
still describe a working v1 deployment. They do not describe this one.

## What runs on the machine

```
                    :443  Caddy  (TLS, HSTS, CSP)
                            │
                    :8080  platform ── engine subprocess
                            ├── :8100  agents        (LangGraph, the 3 examples)
                            └── :8200  sandbox       (user code, one container per decision)
```

Only 80 and 443 are open. The three services bind to loopback, so there is no
port that reaches them without passing through Caddy.

State lives in `/var/lib/arena`, which survives a redeploy: `install.sh` copies
market data in with `cp -n` and never touches the database beside it.

## Secrets

Read from `~/.config/agent-trading-arena/env` on your machine, stored in Secret
Manager, and fetched into `/etc/arena/*.env` (mode 600, owned by the service
user) at boot.

The file is sourced by a shell, so **any value containing a space, `<`, `>`, `&`
or `;` must be quoted**. An unquoted one is a syntax error that fails the whole
file, not just that line. They are never in an image, in instance metadata, or in this
repository.

Two are generated on first deploy and then left alone:

- `arena-model-key-secret` — encrypts users' model API keys. **Rotating it
  makes every stored key undecryptable.** Users would have to register theirs
  again.
- `arena-sandbox-token` — the shared secret the sandbox presents when brokering
  a model call. Safe to rotate; do both services together.

### Sending sign-in emails

Without `RESEND_API_KEY` the platform prints the sign-in link to its own log
instead of sending it. That is right for local work and wrong in production: a
visitor is told to check their inbox and nothing ever arrives. The site now
reports this honestly — with no mail provider the "email me a link" form is not
offered at all, and Google becomes the only way in.

Get a key from [resend.com](https://resend.com) (the free tier is generous), then:

```
RESEND_API_KEY=re_...
ARENA_MAIL_FROM="Agent Trading Arena <hello@your-domain>"
```

**Quote it.** This file is sourced by a shell, so an unquoted `<` is a redirect
and the whole file fails to parse — taking every other secret with it.

The `from` address must be on a domain verified with Resend. Their sandbox
sender works for testing without verifying anything.

### Signing in with Google

Optional. Without `GOOGLE_CLIENT_ID` and `GOOGLE_CLIENT_SECRET` the site offers
only the emailed link, and the Google button is not drawn — the front end asks
`/api/auth/methods` rather than assuming.

To turn it on, create an OAuth client in the Google Cloud console
(**APIs & Services → Credentials → Create credentials → OAuth client ID**,
application type **Web application**) and give it these two entries:

| Field | Value |
|---|---|
| Authorised JavaScript origin | `https://agent-trading-arena.com` |
| Authorised redirect URI | `https://agent-trading-arena.com/api/auth/google/callback` |

The redirect URI must match byte for byte — Google compares the whole string,
including the scheme and the absence of a trailing slash. The platform derives
it from `ARENA_PUBLIC_URL` rather than taking it as its own setting, so there is
only one place for the two to disagree.

Then put the client ID and secret in `~/.config/agent-trading-arena/env` and
redeploy:

```
GOOGLE_CLIENT_ID=...apps.googleusercontent.com
GOOGLE_CLIENT_SECRET=...
```

For local work, add `http://localhost:8080` and
`http://localhost:8080/api/auth/google/callback` to the same client, or make a
second one.


### Payments

Optional. Without `STRIPE_SECRET_KEY` every plan limit is open — that is a
deliberate position, not a broken install, and the platform logs
`billing disabled — every plan limit is open` at boot so it is never a surprise.

In the Stripe dashboard, create two recurring monthly prices and copy their
IDs (they look like `price_1AbC...`):

| Plan | Price |
|---|---|
| Pro | $12 / month |
| Unlimited | $40 / month |

Then add a webhook endpoint at
`https://agent-trading-arena.com/api/billing/webhook`, subscribed to:

- `checkout.session.completed`
- `customer.subscription.created`
- `customer.subscription.updated`
- `customer.subscription.deleted`

Copy its signing secret (`whsec_...`). Nothing a browser sends can move an
account between tiers — only a correctly signed webhook can — so without this
secret webhooks are refused outright rather than trusted.

Put all four in `~/.config/agent-trading-arena/env` and redeploy:

```
STRIPE_SECRET_KEY=sk_live_...
STRIPE_WEBHOOK_SECRET=whsec_...
STRIPE_PRICE_PRO=price_...
STRIPE_PRICE_UNLIMITED=price_...
```

Test-mode keys work identically; use `stripe listen --forward-to
localhost:8080/api/billing/webhook` to drive the flow locally, and note that
the CLI prints its own signing secret which replaces the dashboard one while
you are using it.

The webhook endpoint carries its own API version, set in the dashboard. Newer
versions moved the billing period from the subscription onto its items, so the
parser reads both — but if you pin the endpoint to a version, note that it is
that setting, not anything in this code, that decides the payload shape.

Prices are named by ID, not by amount, so changing what a plan costs is done in
Stripe — but the copy on the pricing page comes from `internal/billing/tiers.go`,
so change both together or the page will advertise the old number.

The consent screen needs the `email` scope and nothing else. That is not a
sensitive scope, so the app does not need Google's verification review; leaving
it in testing mode limits sign-in to the accounts you list as test users.

## After a code change

```bash
PROJECT_ID=your-project DOMAIN=agent-trading-arena.com ./infra/deploy-vm.sh
```

The same command. It uploads the source, rebuilds, and restarts the services.
The database and the market data are untouched.

## Watching it

```bash
gcloud compute ssh arena --zone us-central1-a --command \
  'sudo journalctl -u arena-platform -u arena-agents -u arena-sandbox -f'
```

## What this costs

About **$50/month** for the VM, plus whatever the arena's own model calls come
to — the three example agents each make one call every 30 seconds while the
live arena is running, which is the largest variable. Users' agents spend their
own keys, so that part does not land on you.

To cut it: `ARENA_AUTOSTART=0` in `/etc/arena/platform.env` leaves the site up
with backtests, duels and the ladder, and stops the continuous live session.
That is most of the model spend.
