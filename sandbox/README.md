# The sandbox

Runs strangers' Python where it cannot do harm.

Anyone can write an agent on the site, and the platform then executes it against
market data on a machine we own. That is the whole problem: arbitrary code, from
people we know nothing about, running on our infrastructure, with a language
model's API key somewhere in the building.

## The layers

Four of them, and none is trusted to be sufficient. A container escape gets past
the first; a bug in the audit hook gets past the second; neither gets past both.

### 1. The container — the boundary we actually rely on

```
docker run \
  --network none \
  --read-only --tmpfs /tmp:rw,noexec,nosuid,size=64m \
  --user 10001:10001 \
  --cap-drop ALL --security-opt no-new-privileges \
  --security-opt seccomp=sandbox/seccomp.json \
  --pids-limit 128 --memory 2g --memory-swap 2g --cpus 2 \
  arena-sandbox
```

`--network none` is the important one, and it is why `ask_model()` does not use
HTTP (see below). `--read-only` means the image cannot be modified by what runs
in it. `--pids-limit` is the answer to fork bombs that does not depend on
anything in userspace being correct. The seccomp profile in
[`seccomp.json`](seccomp.json) denies by default and allows about 113 syscalls —
notably not `socket`, `mount`, `ptrace`, `unshare` or `bpf`.

On a host with gVisor available, `--runtime=runsc` replaces the shared kernel
with a user-space one and is worth the latency.

### 2. Resource limits — enforced by the kernel, not by us

Set with `setrlimit` between `fork` and `exec`, so they are in force before the
first line of agent code is compiled. See [`limits.py`](arena_sandbox/limits.py).
They overlap with the container's own ceilings on purpose.

### 3. The audit hook — defence in depth, inside the interpreter

[`guard.py`](arena_sandbox/guard.py) installs a `sys.addaudithook` that refuses
sockets, subprocesses, `ctypes`, and any file read outside the interpreter and
our own packages. A hook cannot be removed once installed, and this one is armed
before any agent code is compiled.

**What it is worth on its own:** it stops ordinary Python. Native code invoked
through a library we did not block could still reach a syscall directly — which
is exactly what seccomp and the empty network namespace are for. Neither layer
is sufficient; together they are good.

### 4. A fresh process per decision

One fork per decision, never reused. A pool would be faster and would also make
one agent's leaked global state the next agent's starting condition. On a ranked
ladder that is a correctness problem, not a performance one.

## The fork server

Importing langgraph costs about 700ms. Paying that per decision is tolerable on
a 30-second arena tick and ruinous for a duel, which runs 250 decisions back to
back — three minutes of a five-minute budget spent on `import`.

So [`zygote.py`](arena_sandbox/zygote.py) imports once and forks per decision.
A fork starts in about ten milliseconds with a copy-on-write duplicate of the
parent's address space: it inherits the loaded modules *and* a private copy of
them.

Measured on this repository: **~1000ms cold, ~53ms warm.** A 250-decision duel
goes from four minutes to thirteen seconds.

Two rules keep it sound, both noted in the source:

- The fork server never executes agent code. It only forks. The guard is armed
  in the child, because an audit hook cannot be uninstalled.
- The fork server stays single-threaded. `fork()` in a threaded process inherits
  locks held by threads that do not exist on the other side. That is why it is
  its own subprocess rather than something the web service does in-process.

## How an agent reaches a model

It does not open a socket. There is no address it can reach.

```
agent process ──inherited socketpair──▶ fork server ──HTTPS──▶ platform ──▶ provider
   (no network,                         (adds the shared          (decrypts
    no credential)                       secret)                   the user's key)
```

The obvious design is an HTTP call to a local proxy. It is also the wrong one:
it means agent code must be allowed to open a socket, and once it can, the
guard's flat refusal has to become a judgement about which address is
acceptable — made inside the process trying to get around it.

Instead the fork server creates a socketpair before forking and hands the child
one end. `ask_model()` writes to that descriptor. The far end is held by the
fork server, which is the only thing in the container with network access and
the only thing holding the shared secret the platform requires.

Consequences, each covered by a test in
[`tests/test_model_channel.py`](tests/test_model_channel.py):

- Agent code holds no credential. `ARENA_SANDBOX_TOKEN` and the platform's
  address are removed from the environment in the child, immediately after the
  fork and before any agent code exists.
- Agent code cannot name a different agent to spend someone else's key. The
  agent id comes from the job the platform sent, never from the running code.
- A provider outage becomes `""`, which `ask_model` is documented to return.
- Sockets are still refused outright. The channel opened no door.

## Failure is an outcome, not an exception

`Runner.run` and `ForkPool.run` never raise. The caller is the arena, and a
sandbox that throws is a sandbox that can stop a session — the one thing this
component exists to prevent. Every failure, including a failure of the sandbox
itself, comes back as an `Outcome` the platform turns into a hold.

Three consecutive failures forfeit an agent's participation
(`platform/internal/sandbox/agent.go`). One is noise — a timeout under load, a
restarted host. A third in a row is a broken agent.

## Known limits

Stated plainly, because a security document that only lists strengths is
marketing.

- **macOS does not enforce `RLIMIT_AS`.** Verified: a process with a 256MB
  address-space limit allocated 512MB. On a developer's Mac the only backstop
  against a memory-hungry agent is the wall clock. Production is Linux, where
  the limit applies and the container's `--memory` applies besides. The test
  that asserts memory is caught by the limit rather than the clock is skipped on
  Darwin rather than quietly passing.
- **The audit hook is not a jail.** See layer 3.
- **The container has not been exercised on this machine**, which has no
  container runtime. Layers 2, 3 and 4 are covered by the 43 tests in `tests/`;
  layer 1 is configuration, reviewed but not run. It needs a real check on a
  Linux host before anything untrusted is accepted in production.

## Running it

```bash
# Tests, against the agents virtualenv (which has langgraph installed).
agents/.venv/bin/python -m pytest sandbox/tests -q

# The service, for local development.
ARENA_SANDBOX_PORT=8200 agents/.venv/bin/python -m arena_sandbox.service
```

| Variable | Meaning |
|---|---|
| `ARENA_SANDBOX_WORKERS` | Concurrent decisions; one fork server each (default 4) |
| `ARENA_SANDBOX_TIMEOUT` | Ceiling on one decision, in seconds (default 15) |
| `ARENA_PLATFORM_BROKER_URL` | Where to forward `ask_model()` |
| `ARENA_SANDBOX_TOKEN` | Shared secret for that call. Held by the fork server only |
