"""The agent service.

One HTTP endpoint that matters: `POST /decide`. The Rust backtest engine calls
it once per bar; the Go orchestrator calls it once per agent per 30-second tick
in the live arena. Same process, same graphs, same code path — which is the
property that lets a backtest say anything at all about live behaviour.

Kept deliberately thin. Everything interesting is in the graphs; this is
transport.
"""

from __future__ import annotations

import logging
import os

from fastapi import FastAPI
from fastapi.responses import JSONResponse
from pydantic import BaseModel

from . import llm
from .contract import DecisionRequest, DecisionResponse
from .registry import available_strategies, decide, get_graph
from .tools import TOOL_NAMES

logging.basicConfig(
    level=os.environ.get("ARENA_LOG_LEVEL", "INFO"),
    format="%(asctime)s %(levelname)s %(name)s %(message)s",
)
log = logging.getLogger("arena.agents")

app = FastAPI(title="Agent Trading Arena — agents", version="0.1.0")


class Health(BaseModel):
    status: str
    strategies: list[str]
    tools: list[str]
    llm_available: bool
    llm_models: dict[str, str]


@app.get("/health", response_model=Health)
def health() -> Health:
    return Health(
        status="ok",
        strategies=available_strategies(),
        tools=TOOL_NAMES,
        llm_available=llm.available(),
        llm_models=llm.DEFAULT_MODELS,
    )


@app.post("/decide", response_model=DecisionResponse)
def post_decide(request: DecisionRequest) -> DecisionResponse:
    return decide(request)


@app.get("/graph/{strategy}")
def graph_shape(strategy: str) -> JSONResponse:
    """The node and edge structure of one strategy's graph.

    The frontend draws this next to the reasoning feed, so a viewer can see
    *which step* an agent is on rather than only what it concluded. It is also
    the clearest evidence that the personalities differ structurally and not
    just by prompt.
    """
    graph = get_graph(strategy)
    try:
        drawable = graph.get_graph()
        nodes = [n for n in drawable.nodes]
        edges = [
            {
                "source": e.source,
                "target": e.target,
                "label": getattr(e, "data", None),
                "conditional": bool(getattr(e, "conditional", False)),
            }
            for e in drawable.edges
        ]
    except Exception as exc:  # pragma: no cover - depends on langgraph internals
        log.warning("could not introspect graph %s: %s", strategy, exc)
        return JSONResponse({"strategy": strategy, "nodes": [], "edges": [], "error": str(exc)})

    return JSONResponse({"strategy": strategy, "nodes": nodes, "edges": edges})


def main() -> None:
    import uvicorn

    uvicorn.run(
        app,
        host=os.environ.get("ARENA_AGENTS_HOST", "127.0.0.1"),
        port=int(os.environ.get("ARENA_AGENTS_PORT", "8100")),
        log_level=os.environ.get("ARENA_LOG_LEVEL", "info").lower(),
    )


if __name__ == "__main__":
    main()
