"""The sandbox as an HTTP service.

Runs on its own machine — a GCE instance with a private IP, reachable only from
the platform. It is deliberately small: one endpoint that runs one decision, and
a health check. Everything interesting is in the layers underneath.

It answers 200 for a failed decision. A failure here is an ordinary outcome —
somebody's agent divided by zero — and the platform needs the reason, not an
exception. A non-2xx is reserved for the service itself being unable to do its
job, which is the only case where retrying elsewhere would help.
"""

from __future__ import annotations

import logging
import os
from contextlib import asynccontextmanager
from concurrent.futures import ThreadPoolExecutor

from fastapi import FastAPI
from fastapi.responses import JSONResponse
from pydantic import BaseModel, Field

from .limits import Limits
from .pool import ForkPool

log = logging.getLogger("arena.sandbox")

# How many decisions may run at once. Each holds a fork server, and each fork
# server holds an interpreter's worth of memory, so this is the knob that
# decides how large the machine has to be.
WORKERS = int(os.environ.get("ARENA_SANDBOX_WORKERS", "4"))
WALL_CLOCK = float(os.environ.get("ARENA_SANDBOX_TIMEOUT", "15"))
BROKER_URL = os.environ.get("ARENA_MODEL_BROKER_URL", "")

@asynccontextmanager
async def lifespan(_: FastAPI):
    yield
    # Fork servers are real processes holding real memory. Shutting down
    # without reaping them leaves an interpreter per worker behind on a host
    # that is probably being replaced for a reason.
    pools.close()


app = FastAPI(title="Agent Trading Arena — sandbox", version="0.1.0", lifespan=lifespan)


class RunRequest(BaseModel):
    code: str
    request: dict = Field(default_factory=dict)
    # Whose model key an ask_model() call spends. Sent by the platform beside
    # the code, never taken from the request body the agent can rewrite.
    agent_id: int = 0
    # The caller may ask for less than the service's ceiling, never more: a
    # duel wants a short leash, and nobody gets to extend it.
    timeout_seconds: float | None = None


class _Pools:
    """One fork server per worker, handed out round-robin.

    A fork server serialises decisions on its pipe, so concurrency comes from
    having several. They are created on first use, which keeps a platform that
    never sandboxes anything from paying for four warm interpreters.
    """

    def __init__(self, count: int) -> None:
        self._pools = [
            ForkPool(limits=Limits(), wall_clock_seconds=WALL_CLOCK, broker_url=BROKER_URL)
            for _ in range(max(1, count))
        ]
        self._next = 0
        self._executor = ThreadPoolExecutor(max_workers=max(1, count))

    def take(self) -> ForkPool:
        pool = self._pools[self._next % len(self._pools)]
        self._next += 1
        return pool

    def close(self) -> None:
        for pool in self._pools:
            pool.close()
        self._executor.shutdown(wait=False)

    @property
    def executor(self) -> ThreadPoolExecutor:
        return self._executor


pools = _Pools(WORKERS)


@app.get("/health")
def health() -> dict:
    return {"status": "ok", "workers": WORKERS, "timeout_seconds": WALL_CLOCK}


@app.post("/run")
async def run(body: RunRequest) -> JSONResponse:
    """Run one decision.

    Dispatched to a thread because ForkPool blocks on a pipe, and blocking the
    event loop would make one slow agent everyone else's problem.
    """
    import asyncio

    pool = pools.take()
    if body.timeout_seconds is not None:
        # Only ever downward.
        pool._config.wall_clock_seconds = max(0.5, min(body.timeout_seconds, WALL_CLOCK))

    loop = asyncio.get_running_loop()
    outcome = await loop.run_in_executor(
        pools.executor, pool.run, body.code, body.request, body.agent_id
    )

    return JSONResponse({
        "ok": outcome.ok,
        "decision": outcome.decision,
        "error": outcome.error,
        "error_kind": outcome.error_kind,
        "stdout": outcome.stdout,
        "duration_ms": outcome.duration_ms,
        "timed_out": outcome.timed_out,
    })


@app.post("/decide")
async def decide(request: dict) -> JSONResponse:
    """The engine's agent protocol, served out of the sandbox.

    The engine speaks one language to every agent — POST a DecisionRequest to
    /decide, read a DecisionResponse back — and knows nothing about code or
    sandboxes. That uniformity is worth keeping: it means a duel can put a
    built-in strategy against somebody's Python without the engine having a
    branch for it.

    So the code travels inside the request, in the `config` the platform
    attached to this agent. The sandbox is stateless as a result: any host can
    serve any decision, nothing needs uploading first, and a rolled-back
    version takes effect on the very next bar.
    """
    import asyncio

    config = request.get("config") or {}
    code = config.get("code") if isinstance(config, dict) else None
    if not isinstance(code, str) or not code.strip():
        # The engine treats `error` as a failed decision and holds, which is
        # exactly right: this agent cannot trade, and the arena carries on.
        return JSONResponse({
            "actions": [],
            "reasoning": {"thesis": "no code", "decided_by": "sandbox"},
            "error": "this agent has no code attached to its decision request",
        })

    agent_id = int(request.get("agent_id") or 0)
    pool = pools.take()
    loop = asyncio.get_running_loop()
    outcome = await loop.run_in_executor(pools.executor, pool.run, code, request, agent_id)

    if not outcome.ok or outcome.decision is None:
        return JSONResponse({
            "actions": [],
            "reasoning": {"thesis": "no decision", "decided_by": "sandbox"},
            "latency_ms": outcome.duration_ms,
            "error": outcome.error or "the agent produced no decision",
        })

    decision = dict(outcome.decision)
    decision["latency_ms"] = outcome.duration_ms
    return JSONResponse(decision)


@app.get("/health/ready")
def ready() -> dict:
    """The engine health-checks its agent endpoint before a run."""
    return {"status": "ok"}


def main() -> None:  # pragma: no cover - the entry point
    import uvicorn

    uvicorn.run(
        app,
        host=os.environ.get("ARENA_SANDBOX_HOST", "127.0.0.1"),
        port=int(os.environ.get("ARENA_SANDBOX_PORT", "8200")),
        # Lowercase for uvicorn. See arena_agents.server.log_level for why
        # this variable needs normalising rather than passing through.
        log_level=(os.environ.get("ARENA_LOG_LEVEL") or "info").strip().lower(),
    )


if __name__ == "__main__":  # pragma: no cover
    main()
