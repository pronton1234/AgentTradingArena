"""A warm process that forks a fresh child for every decision.

Importing langgraph costs about 700ms. Paying that once per decision is
tolerable for a live arena on a 30-second tick and ruinous for a duel, which
runs 250 decisions back to back — three minutes of a five-minute budget spent
on `import`.

So the imports happen once, here, and each decision runs in a fork. A fork
starts in about ten milliseconds and gets a copy-on-write duplicate of this
process's address space, which means it inherits the loaded modules *and* a
private copy of them: an agent that monkeypatches pydantic, exhausts memory or
leaves a thread running affects only its own copy, and the next decision forks
again from a process that has never executed anyone's code.

That last property is the reason this is a fork server and not a worker pool.
A pool reuses interpreters, so one agent's leaked global state becomes the next
agent's starting condition — on a ranked ladder that is not a performance
trade-off, it is a correctness one.

Two rules keep it sound:

  - This process must never execute agent code. It compiles and runs nothing;
    it only forks. The guard is armed in the child, after the fork, because an
    audit hook cannot be removed once installed and arming it here would end
    the server's usefulness with the first decision.
  - This process must stay single-threaded. fork() in a threaded process
    inherits locks held by threads that do not exist on the other side, and the
    child deadlocks. That is why the fork server is its own subprocess rather
    than something the web service does in-process.

The protocol is a 10-digit decimal length followed by that many bytes of JSON,
in both directions, so the parent never has to guess where a message ends.
"""

from __future__ import annotations

import json
import os
import signal
import socket
import sys
import time

HEADER_BYTES = 10
# A decision that produces more than this has gone wrong in a way we do not
# need to preserve faithfully.
MAX_MESSAGE_BYTES = 8 * 1024 * 1024
# How long to wait for a forked child to finish writing after it is signalled.
REAP_GRACE_SECONDS = 1.0


def _read_message(stream) -> dict | None:
    header = stream.read(HEADER_BYTES)
    if not header or len(header) < HEADER_BYTES:
        return None
    try:
        length = int(header)
    except ValueError:
        return None
    if length <= 0 or length > MAX_MESSAGE_BYTES:
        return None
    body = stream.read(length)
    if len(body) < length:
        return None
    try:
        return json.loads(body)
    except json.JSONDecodeError:
        return None


def _write_message(stream, payload: dict) -> None:
    body = json.dumps(payload).encode()
    if len(body) > MAX_MESSAGE_BYTES:
        body = json.dumps({
            "ok": False,
            "error_kind": "oversized",
            "error": "the decision was larger than the sandbox will return",
            "decision": None,
            "stdout": "",
        }).encode()
    stream.write(f"{len(body):0{HEADER_BYTES}d}".encode())
    stream.write(body)
    stream.flush()


def _run_child(job: dict, write_fd: int, model_fd: int | None) -> None:
    """Everything after the fork. Never returns — always _exit.

    _exit rather than sys.exit or a normal return: this process shares file
    descriptors and buffered state with the fork server, and unwinding through
    atexit handlers or flushing inherited buffers would corrupt the parent's
    own streams.
    """
    try:
        # Its own process group, so the server can signal this decision and
        # everything it spawned without touching itself.
        os.setsid()
    except OSError:
        pass

    # Before anything else, and before any agent code exists: the fork server
    # holds the platform's address and the shared secret, and a fork inherits
    # its parent's environment. The child has a descriptor instead, which is
    # all it needs and grants nothing on its own.
    for name in ("ARENA_PLATFORM_BROKER_URL", "ARENA_PLATFORM_HISTORY_URL", "ARENA_SANDBOX_TOKEN"):
        os.environ.pop(name, None)

    if model_fd is not None:
        # The agent's only channel to anything outside its own process. Not a
        # socket it opened, not a URL, not a key: one inherited descriptor
        # whose far end is held by this process's parent.
        from .modelchannel import FD_ENV

        os.environ[FD_ENV] = str(model_fd)

    try:
        from .limits import Limits, apply

        raw = job.get("limits") or {}
        apply(Limits(**{k: int(v) for k, v in raw.items() if isinstance(v, (int, float))}))
    except Exception:
        # A limit we could not set is not a reason to skip the decision; the
        # container's own ceilings still apply.
        pass

    result: dict
    try:
        from .child import run
        from .guard import install

        install(
            readable=job.get("readable_roots") or [],
            writable=job.get("writable_roots") or [],
        )
        result = run(job)
    except BaseException as exc:
        result = {
            "ok": False,
            "error_kind": type(exc).__name__,
            "error": str(exc),
            "decision": None,
            "stdout": "",
        }

    try:
        payload = json.dumps(result).encode()
        os.write(write_fd, f"{len(payload):0{HEADER_BYTES}d}".encode())
        # os.write is not guaranteed to write everything in one call.
        written = 0
        while written < len(payload):
            written += os.write(write_fd, payload[written:])
    except Exception:
        pass
    finally:
        os._exit(0)


def _collect(read_fd: int, pid: int, deadline: float, model_sock, job: dict) -> dict:
    """Read the child's answer, serving its model calls, killing it if it overruns.

    Both channels are watched at once. Serving the model call only after the
    decision finished would deadlock — the child is blocked waiting for the
    answer — and serving it first would mean not noticing that the child died
    while we were waiting on a provider.
    """
    chunks: list[bytes] = []
    expected: int | None = None
    timed_out = False

    os.set_blocking(read_fd, False)
    model_fd = model_sock.fileno()
    model_sock.setblocking(True)
    import select

    while True:
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            timed_out = True
            break
        ready, _, _ = select.select([read_fd, model_fd], [], [], min(remaining, 0.25))
        if not ready:
            continue

        if model_fd in ready:
            _serve_model_call(model_fd, job)
            continue

        try:
            chunk = os.read(read_fd, 65536)
        except BlockingIOError:
            continue
        except OSError:
            break
        if not chunk:
            break
        chunks.append(chunk)
        joined = b"".join(chunks)
        if expected is None and len(joined) >= HEADER_BYTES:
            try:
                expected = int(joined[:HEADER_BYTES])
            except ValueError:
                break
        if expected is not None and len(joined) >= HEADER_BYTES + expected:
            break

    _reap(pid)

    if timed_out:
        return {
            "ok": False,
            "error_kind": "timeout",
            "error": "the agent did not finish in time",
            "decision": None,
            "stdout": "",
            "timed_out": True,
        }

    joined = b"".join(chunks)
    if len(joined) < HEADER_BYTES:
        return _died(pid, joined)
    try:
        length = int(joined[:HEADER_BYTES])
        return json.loads(joined[HEADER_BYTES : HEADER_BYTES + length])
    except (ValueError, json.JSONDecodeError):
        return _died(pid, joined)


def _serve_model_call(model_fd: int, job: dict) -> None:
    """Answer one ask_model() from the running decision.

    This process is the only thing in the container with network access, and it
    is the only thing that holds the shared secret the platform requires. The
    agent gets back a string.
    """
    from . import modelchannel

    request = modelchannel.receive(model_fd)
    if request is None:
        return  # the child closed the channel, or sent nonsense

    # Absent type means a model call: a child from an older build is still
    # answered rather than left waiting on a read that never returns.
    kind = str(request.get("type") or modelchannel.KIND_MODEL)

    if kind == modelchannel.KIND_HISTORY:
        reply: dict = {"bars": []}
        try:
            reply = {"bars": _fetch_history(request, job)}
        except Exception:
            reply = {"bars": []}
        try:
            modelchannel.send(model_fd, reply)
        except (OSError, ValueError):
            pass
        return

    text = ""
    try:
        text = _forward_to_platform(request, job)
    except Exception:
        # ask_model is documented to return "" on any failure. An outage at a
        # provider must not become a crash in somebody's strategy.
        text = ""
    try:
        modelchannel.send(model_fd, {"text": text})
    except (OSError, ValueError):
        pass


def _forward_to_platform(request: dict, job: dict) -> str:
    import urllib.request

    url = os.environ.get("ARENA_PLATFORM_BROKER_URL", "")
    token = os.environ.get("ARENA_SANDBOX_TOKEN", "")
    if not url or not token:
        return ""

    payload = json.dumps({
        # The agent id comes from the job the platform sent us, never from the
        # running code. Otherwise any agent could name another and spend that
        # user's key.
        "agent_id": job.get("agent_id") or 0,
        "session_id": str(request.get("session_id") or ""),
        "prompt": str(request.get("prompt") or "")[:8000],
        "max_tokens": int(request.get("max_tokens") or 300),
    }).encode()

    http = urllib.request.Request(
        url,
        data=payload,
        headers={"Content-Type": "application/json", "X-Arena-Sandbox-Token": token},
        method="POST",
    )
    with urllib.request.urlopen(http, timeout=45) as response:
        body = json.load(response)
    return str(body.get("text") or "")


def _died(pid: int, partial: bytes) -> dict:
    return {
        "ok": False,
        "error_kind": "killed",
        "error": "the agent produced no decision — it was killed, most likely for using too much memory",
        "decision": None,
        "stdout": partial[-2048:].decode("utf-8", "replace"),
    }


def _reap(pid: int) -> None:
    """Make sure the decision and everything it started are gone."""
    for sig in (signal.SIGKILL,):
        try:
            os.killpg(pid, sig)
        except (ProcessLookupError, PermissionError, OSError):
            pass
    deadline = time.monotonic() + REAP_GRACE_SECONDS
    while time.monotonic() < deadline:
        try:
            done, _ = os.waitpid(pid, os.WNOHANG)
        except ChildProcessError:
            return
        except OSError:
            return
        if done:
            return
        time.sleep(0.02)
    try:
        os.waitpid(pid, os.WNOHANG)
    except (ChildProcessError, OSError):
        pass


def _preload() -> str:
    from .child import _preload as preload_modules

    return preload_modules()


def main() -> int:
    stdin = sys.stdin.buffer
    stdout = sys.stdout.buffer

    error = _preload()
    # Tell the parent we are warm, and whether the image is usable, before it
    # sends the first job — otherwise a broken image looks like a slow one.
    _write_message(stdout, {"ready": not error, "error": error})
    if error:
        return 1

    while True:
        job = _read_message(stdin)
        if job is None:
            return 0  # the parent closed the pipe

        wall_clock = float(job.get("wall_clock") or 15.0)
        read_fd, write_fd = os.pipe()
        # A socketpair rather than two pipes: the model channel is a
        # conversation, and one bidirectional descriptor is simpler to hand to
        # a child than a pair whose numbers it has to be told twice.
        parent_model_fd, child_model_fd = socket.socketpair(socket.AF_UNIX, socket.SOCK_STREAM)
        started = time.monotonic()

        try:
            pid = os.fork()
        except OSError as exc:
            os.close(read_fd)
            os.close(write_fd)
            parent_model_fd.close()
            child_model_fd.close()
            _write_message(stdout, {
                "ok": False,
                "error_kind": "fork_failed",
                "error": f"the sandbox could not start a decision: {exc}",
                "decision": None,
                "stdout": "",
            })
            continue

        if pid == 0:
            os.close(read_fd)
            parent_model_fd.close()
            _run_child(job, write_fd, child_model_fd.fileno())
            os._exit(0)  # unreachable; _run_child never returns

        os.close(write_fd)
        child_model_fd.close()
        try:
            result = _collect(read_fd, pid, started + wall_clock, parent_model_fd, job)
        finally:
            for closer in (lambda: os.close(read_fd), parent_model_fd.close):
                try:
                    closer()
                except OSError:
                    pass
        result["duration_ms"] = (time.monotonic() - started) * 1000
        _write_message(stdout, result)


if __name__ == "__main__":
    raise SystemExit(main())


# HISTORY_BUDGET is how many symbols one decision may look up.
#
# The callback is for a closer look at a shortlist. Without a cap, an agent
# could reassemble a five-hundred-symbol universe one request at a time and
# reintroduce exactly the cost the screening row exists to avoid.
HISTORY_BUDGET = 25

_history_used = 0


def reset_history_budget() -> None:
    """Called between decisions. Each one gets its own allowance."""
    global _history_used
    _history_used = 0


def _fetch_history(request: dict, job: dict) -> list[dict]:
    """Answer one history() from the running decision.

    The moment being decided comes from `job`, which the platform sent, and
    never from `request`, which the agent controls. That is the whole of the
    lookahead guard on this side: an agent cannot ask to see further forward
    than the decision it is making, because it is not the one saying when that
    is.
    """
    import urllib.request

    global _history_used
    if _history_used >= HISTORY_BUDGET:
        return []
    _history_used += 1

    url = os.environ.get("ARENA_PLATFORM_HISTORY_URL", "")
    token = os.environ.get("ARENA_SANDBOX_TOKEN", "")
    as_of = int(job.get("as_of") or 0)
    if not url or not token or as_of <= 0:
        # No as_of means the platform did not tell us when "now" is. Returning
        # nothing is the only safe answer; guessing would be guessing about the
        # future.
        return []

    payload = json.dumps({
        "symbol": str(request.get("symbol") or "")[:32],
        "interval": str(job.get("interval") or "1d"),
        "bars": int(request.get("bars") or 200),
        "as_of": as_of,
    }).encode()

    http = urllib.request.Request(
        url,
        data=payload,
        headers={"Content-Type": "application/json", "X-Arena-Sandbox-Token": token},
        method="POST",
    )
    with urllib.request.urlopen(http, timeout=10) as response:
        body = json.loads(response.read(4 << 20))
    rows = body.get("bars")
    return rows if isinstance(rows, list) else []
