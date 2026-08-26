"""Strategy registry and the single entry point for making a decision."""

from __future__ import annotations

import logging
import time
from typing import Callable

from .contract import DecisionRequest, DecisionResponse, Reasoning
from .graphs import contrarian, event_binary, market_maker, momentum
from .tools import BundleContext

log = logging.getLogger(__name__)

_BUILDERS: dict[str, Callable[[], object]] = {
    "momentum": momentum.build,
    "contrarian": contrarian.build,
    "market_maker": market_maker.build,
    "event_binary": event_binary.build,
}

# Graphs are compiled once and reused. Compilation is not free, and at 30-second
# ticks across many agents it would otherwise dominate the decision latency the
# UI displays.
_COMPILED: dict[str, object] = {}


def available_strategies() -> list[str]:
    return sorted(_BUILDERS)


def get_graph(strategy: str):
    """Compile (or fetch) the graph for a strategy, falling back to momentum."""
    key = strategy if strategy in _BUILDERS else "momentum"
    if key not in _COMPILED:
        _COMPILED[key] = _BUILDERS[key]()
    return _COMPILED[key]


def decide(request: DecisionRequest) -> DecisionResponse:
    """Run one decision through the agent's graph.

    Any exception becomes a hold with the error recorded. An agent that throws
    should lose its turn, never the session — the same policy the platform
    applies to a third-party webhook agent that times out.
    """
    started = time.perf_counter()
    ctx = BundleContext(request)

    try:
        graph = get_graph(request.strategy)
        final = graph.invoke(
            {
                "request": request,
                "ctx": ctx,
                "signals": {},
                "proposal": {},
                "used_llm": False,
            }
        )
    except Exception as exc:
        log.exception("agent %s failed", request.agent_name)
        response = DecisionResponse.hold(f"agent raised {type(exc).__name__}: {exc}")
        response.error = str(exc)
        response.latency_ms = (time.perf_counter() - started) * 1000
        return response

    actions = list(ctx.pending)
    if not actions:
        from .contract import Hold

        actions = [Hold()]

    return DecisionResponse(
        actions=actions,
        reasoning=Reasoning(
            thesis=final.get("thesis", ""),
            explanation=final.get("explanation", ""),
            confidence=float(final.get("confidence", 0.0) or 0.0),
            signals={
                k: v
                for k, v in (final.get("signals") or {}).items()
                if isinstance(v, (int, float, str, bool)) or v is None
            },
            decided_by=final.get("decided_by") or f"{request.strategy}:deterministic",
            used_llm=bool(final.get("used_llm", False)),
            model=final.get("model"),
        ),
        latency_ms=(time.perf_counter() - started) * 1000,
    )
