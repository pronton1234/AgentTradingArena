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
from pydantic import BaseModel, Field

from . import llm
from .authoring import GeneratedAgent, describe, generate, revise, validate
from .contract import DecisionRequest, DecisionResponse
from .registry import available_strategies, decide, get_graph
from .tools import TOOL_NAMES

def log_level(default: str = "INFO") -> str:
    """The configured log level, in the case Python's logging insists on.

    Read in two places with two conventions: `logging` wants "INFO" and uvicorn
    wants "info". Setting ARENA_LOG_LEVEL=info — the obvious thing to write —
    therefore crashed this module on import, before anything had a chance to
    log why. One function, so the two cannot disagree again.
    """
    value = (os.environ.get("ARENA_LOG_LEVEL") or default).strip().upper()
    # An unrecognised level should not stop the service starting; a service
    # that will not boot is a worse outcome than one that is chattier than
    # asked.
    return value if value in {"CRITICAL", "ERROR", "WARNING", "INFO", "DEBUG"} else default


logging.basicConfig(
    level=log_level(),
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


# ---------------------------------------------------------------- authoring
#
# Everything below serves the in-browser agent editor. Generation and
# validation are deliberately separate calls: a user who edits the code by hand
# still needs to check it, and re-validating is cheap where re-generating is
# neither cheap nor deterministic.


class GenerateBody(BaseModel):
    description: str
    model: str = "claude-opus-5"


class CodeBody(BaseModel):
    code: str


class Turn(BaseModel):
    """One exchange in the builder conversation."""

    role: str
    content: str


class ReviseBody(BaseModel):
    code: str
    message: str
    # Oldest first. Bounded here as well as in revise() so a client cannot
    # spend the model's whole context by replaying a long history.
    history: list[Turn] = Field(default_factory=list, max_length=40)
    model: str = "claude-opus-5"


def _authored(result: GeneratedAgent) -> dict:
    return {
        "code": result.code,
        "ok": result.ok,
        "error": result.error,
        "nodes": result.nodes,
        "edges": result.edges,
        "sample": result.sample,
        "summary": describe(result.code),
    }


@app.post("/author/generate")
def author_generate(body: GenerateBody) -> JSONResponse:
    """Description in, a validated agent module out.

    The result is returned whether or not it validates. A user who can see the
    code and the error can fix it or re-prompt; hiding a near-miss behind a 500
    would throw away the most useful thing we have.
    """
    try:
        code = generate(body.description, model=body.model)
    except ValueError as exc:
        return JSONResponse({"error": str(exc)}, status_code=400)
    except RuntimeError as exc:
        return JSONResponse({"error": str(exc)}, status_code=503)
    except Exception as exc:
        log.warning("generation failed: %s", exc)
        return JSONResponse({"error": f"the model could not be reached: {exc}"}, status_code=502)

    return JSONResponse(_authored(validate(code)))


@app.post("/author/revise")
def author_revise(body: ReviseBody) -> JSONResponse:
    """Edit an existing agent from a request in plain English.

    The whole point of the conversation is that it edits rather than replaces:
    somebody twenty exchanges into an agent has made twenty decisions, and a
    fresh generation would quietly undo all of them.
    """
    try:
        revision = revise(
            body.code,
            body.message,
            history=[t.model_dump() for t in body.history],
            model=body.model,
        )
    except ValueError as exc:
        return JSONResponse({"error": str(exc)}, status_code=400)
    except RuntimeError as exc:
        return JSONResponse({"error": str(exc)}, status_code=503)
    except Exception as exc:
        log.warning("revision failed: %s", exc)
        return JSONResponse({"error": f"the model could not be reached: {exc}"}, status_code=502)

    out = _authored(validate(revision.code))
    # What changed, in the editor's own words. Shown in the conversation, so a
    # revision that broke something still explains what it was trying to do.
    out["said"] = revision.summary
    return JSONResponse(out)


@app.post("/author/validate")
def author_validate(body: CodeBody) -> JSONResponse:
    """Compile, build, and run one real decision against the shared fixture."""
    return JSONResponse(_authored(validate(body.code)))


@app.post("/author/graph")
def author_graph(body: CodeBody) -> JSONResponse:
    """The shape of posted code, for the editor's diagram.

    Same output as /graph/{strategy}, but for an agent that does not exist yet.
    """
    result = validate(body.code)
    return JSONResponse({
        "nodes": result.nodes,
        "edges": result.edges,
        "ok": result.ok,
        "error": result.error,
    })


def main() -> None:
    import uvicorn

    uvicorn.run(
        app,
        host=os.environ.get("ARENA_AGENTS_HOST", "127.0.0.1"),
        port=int(os.environ.get("ARENA_AGENTS_PORT", "8100")),
        log_level=log_level().lower(),
    )


if __name__ == "__main__":
    main()
