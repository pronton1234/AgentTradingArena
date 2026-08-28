"""How a sandboxed agent reaches a model without touching the network.

The obvious design is an HTTP call to a proxy. It is also the wrong one: it
means agent code must be allowed to open a socket, and once it can open one the
guard's flat refusal of `socket.__new__` has to become a judgement about which
address is acceptable — enforced inside the process that is trying to get
around it.

So there is no socket. The fork server hands each decision one end of a
socketpair it created before forking, and the agent's `ask_model` writes to that
file descriptor. The other end is held by the fork server, which is trusted, is
the only thing in the container with network access, and is what adds the shared
secret the platform requires. Agent code holds no credential and has no route
anywhere except a pipe to its own supervisor.

The wire format is the same 10-digit length prefix used everywhere else here.
"""

from __future__ import annotations

import json
import os

HEADER_BYTES = 10
MAX_MESSAGE_BYTES = 1 << 20

# The environment variable naming the inherited descriptor. It is a number, not
# a URL and not a key: knowing it grants nothing that holding the descriptor
# did not already grant.
FD_ENV = "ARENA_MODEL_FD"


def _write_all(fd: int, payload: bytes) -> None:
    written = 0
    while written < len(payload):
        written += os.write(fd, payload[written:])


def _read_exactly(fd: int, count: int) -> bytes:
    chunks: list[bytes] = []
    got = 0
    while got < count:
        chunk = os.read(fd, count - got)
        if not chunk:
            break
        chunks.append(chunk)
        got += len(chunk)
    return b"".join(chunks)


def send(fd: int, message: dict) -> None:
    body = json.dumps(message).encode()
    if len(body) > MAX_MESSAGE_BYTES:
        raise ValueError("message too large")
    _write_all(fd, f"{len(body):0{HEADER_BYTES}d}".encode() + body)


def receive(fd: int) -> dict | None:
    header = _read_exactly(fd, HEADER_BYTES)
    if len(header) < HEADER_BYTES:
        return None
    try:
        length = int(header)
    except ValueError:
        return None
    if length <= 0 or length > MAX_MESSAGE_BYTES:
        return None
    body = _read_exactly(fd, length)
    if len(body) < length:
        return None
    try:
        return json.loads(body)
    except json.JSONDecodeError:
        return None


# What a message on this channel is for. Absent means a model call, so a child
# from an older build still gets answered.
KIND_MODEL = "model"
KIND_HISTORY = "history"


def fetch_history(symbol: str, bars: int, agent_id: int, session_id: str) -> list[dict]:
    """Ask the supervisor for bars on one symbol. Returns [] if anything fails.

    Note what is *not* a parameter: the moment being decided. The agent does not
    say how far back "back" is measured from, because the agent is the thing
    that benefits from getting it wrong. The supervisor supplies it from the job
    the platform sent, and the platform refuses anything at or after it.

    Same silence-on-failure contract as ask_model: a strategy must not crash
    because a lookup was unavailable.
    """
    raw_fd = os.environ.get(FD_ENV)
    if not raw_fd:
        return []
    try:
        fd = int(raw_fd)
    except ValueError:
        return []

    try:
        send(fd, {
            "type": KIND_HISTORY,
            "symbol": str(symbol)[:32],
            "bars": max(1, min(int(bars), 400)),
            "agent_id": agent_id,
            "session_id": session_id,
        })
        reply = receive(fd)
    except (OSError, ValueError):
        return []
    if not reply:
        return []
    rows = reply.get("bars")
    return rows if isinstance(rows, list) else []


def ask(prompt: str, max_tokens: int, agent_id: int, session_id: str) -> str:
    """Called from inside the agent's process. Returns "" if anything goes wrong.

    Never raises, for the same reason the rest of this path never raises: an
    agent that crashes because a model was unavailable has forfeited its turn
    over somebody else's outage.
    """
    raw_fd = os.environ.get(FD_ENV)
    if not raw_fd:
        return ""
    try:
        fd = int(raw_fd)
    except ValueError:
        return ""

    try:
        send(fd, {
            "type": KIND_MODEL,
            "prompt": prompt[:8000],
            "max_tokens": max(1, min(int(max_tokens), 1024)),
            "agent_id": agent_id,
            "session_id": session_id,
        })
        reply = receive(fd)
    except (OSError, ValueError):
        return ""
    if not reply:
        return ""
    return str(reply.get("text") or "")
