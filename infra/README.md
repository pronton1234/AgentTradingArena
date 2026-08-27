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
user) at boot. They are never in an image, in instance metadata, or in this
repository.

Two are generated on first deploy and then left alone:

- `arena-model-key-secret` — encrypts users' model API keys. **Rotating it
  makes every stored key undecryptable.** Users would have to register theirs
  again.
- `arena-sandbox-token` — the shared secret the sandbox presents when brokering
  a model call. Safe to rotate; do both services together.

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
