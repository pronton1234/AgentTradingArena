"""Turning a description into a real agent.

Someone writes what they want their agent to do; this produces a LangGraph
module that does it. Not a configuration mapped onto one of our built-in
strategies — an actual graph with the nodes and branches they described, which
they can read, edit and re-generate.

Two things make that work reliably. The model writes against `sdk.py`, a small
documented vocabulary rather than the whole package. And nothing is stored until
it has been compiled and run against a real decision, in a separate process, so
a graph that does not work never reaches the arena.
"""

from __future__ import annotations

import json
import os
import subprocess
import sys
import tempfile
import textwrap
from dataclasses import dataclass, field
from pathlib import Path

from .llm import available, get_model

# Long enough for a graph that does real work, short enough that a runaway
# import loop is caught rather than hanging the request.
VALIDATION_TIMEOUT_SECONDS = 20

WORKED_EXAMPLE = '''\
"""Breakout: buy a market making a new high, get out when it stalls."""

from arena_agents.sdk import (
    AgentState, StateGraph, START, END,
    symbols, technicals, history, position, size_for,
    buy, close_position, hold, say, note,
)

LOOKBACK = 20


def observe(state: AgentState) -> AgentState:
    """Find the market closest to breaking out of its recent range."""
    best, best_ratio = "", 0.0
    for symbol in symbols(state):
        bars = history(state, symbol, LOOKBACK)
        if len(bars) < LOOKBACK:
            continue
        high = max(b["high"] for b in bars[:-1])
        last = bars[-1]["close"]
        ratio = last / high if high > 0 else 0.0
        if ratio > best_ratio:
            best, best_ratio = symbol, ratio
    return {**state, "signals": {"symbol": best, "ratio": best_ratio}}


def has_candidate(state: AgentState) -> str:
    return "act" if state["signals"].get("symbol") else "quiet"


def act(state: AgentState) -> AgentState:
    symbol = state["signals"]["symbol"]
    ratio = state["signals"]["ratio"]
    held = position(state, symbol)
    rsi = technicals(state, symbol).get("rsi")

    if held > 0 and ratio < 0.97:
        return {
            **say(state, f"{symbol} has fallen back into its range",
                  "The breakout that justified this position did not hold, so I am getting out.", 0.6),
            "actions": close_position(state, symbol),
        }

    if held <= 0 and ratio >= 1.0 and (rsi is None or rsi < 78):
        qty = size_for(state, symbol, 0.25)
        if qty <= 0:
            return {**say(state, f"{symbol} broke out but I have no room to buy",
                          "My position limit is already used up.", 0.3), "actions": [hold()]}
        return {
            **say(state, f"{symbol} just made a new {LOOKBACK}-day high",
                  f"It closed above everything in the last {LOOKBACK} days, which is the move I am "
                  "looking for. Buying and holding while it runs.", 0.65),
            "actions": [buy(symbol, qty), note(f"bought {symbol} on a breakout")],
        }

    return {**say(state, f"{symbol or 'nothing'} is still inside its range",
                  "Waiting for a close above the recent high.", 0.2), "actions": [hold()]}


def quiet(state: AgentState) -> AgentState:
    return {**say(state, "not enough history yet",
                  "Waiting for enough price data to know where the range is."), "actions": [hold()]}


def build():
    g = StateGraph(AgentState)
    g.add_node("observe", observe)
    g.add_node("act", act)
    g.add_node("quiet", quiet)
    g.add_edge(START, "observe")
    g.add_conditional_edges("observe", has_candidate, {"act": "act", "quiet": "quiet"})
    g.add_edge("act", END)
    g.add_edge("quiet", END)
    return g.compile()
'''

SYSTEM_PROMPT = f"""You write trading agents as LangGraph graphs for the Agent Trading Arena.

The user describes an agent. You write a complete Python module that implements \
**exactly what they described** — their nodes, their branching, their conditions. \
Do not substitute a strategy you know better. If they ask for a three-stage \
pipeline with a volatility filter, build that, not a moving-average crossover.

## Hard requirements

1. Import only from `arena_agents.sdk`. No other imports at all — no requests, \
no os, no pandas, no numpy. The sdk gives you everything you can reach.
2. Define `build()` returning a compiled graph. That is the entry point.
3. Every node takes `AgentState` and returns `AgentState`.
4. Set `actions` on the state. Use `hold()` when doing nothing — an empty list \
reads as a bug.
5. Call `say(state, thesis, explanation, confidence)` on every path. This is \
shown live to people watching; write plain English, no jargon like "sigma" or \
"adverse selection".
6. Size with `size_for(state, symbol, fraction)` and check it is above zero. It \
respects the platform's risk limits, which are enforced regardless.
7. Handle missing data. Indicators return None before enough history exists, \
and None is not zero.

## The SDK

Reading: `symbols(state)`, `is_open(state, sym)`, `can_short(state, sym)`, \
`quote(state, sym)`, `technicals(state, sym)`, `history(state, sym, bars)`, \
`book(state, sym, depth)`, `position(state, sym)`, `portfolio(state)`, \
`limits(state)`, `open_orders(state)`, `notes(state)`.

Acting: `buy(sym, qty)`, `sell(sym, qty)`, `limit_buy(sym, qty, price)`, \
`limit_sell(sym, qty, price)`, `close_position(state, sym)`, `cancel(order_id)`, \
`hold()`, `note(text, tag)`.

Sizing and speech: `size_for(state, sym, fraction)`, `say(state, thesis, explanation, confidence)`.

Judgment: `ask_model(state, prompt)` returns a string, or "" when no model is \
available — always handle the empty case. Use it for judgment a formula cannot \
make. It costs money and takes seconds, so do not call it on every decision \
unless the user asked for that.

`technicals` keys: last, sma_fast, sma_slow, ema_fast, ema_slow, rsi, atr, \
zscore, realized_vol, momentum, bollinger_upper, bollinger_lower, trend_strength.

## A complete, working example

```python
{WORKED_EXAMPLE}```

## Output

Return only the Python module. No prose, no markdown fences, no explanation.
Start with a docstring naming the strategy in one line.
"""


@dataclass
class GeneratedAgent:
    code: str
    ok: bool
    error: str = ""
    nodes: list[str] = field(default_factory=list)
    edges: list[dict] = field(default_factory=list)
    sample: dict | None = None


def strip_fences(text: str) -> str:
    """Remove markdown fences a model added despite being asked not to."""
    text = text.strip()
    if not text.startswith("```"):
        return text
    lines = text.splitlines()
    if lines and lines[0].startswith("```"):
        lines = lines[1:]
    if lines and lines[-1].strip() == "```":
        lines = lines[:-1]
    return "\n".join(lines).strip()


# A whole agent module runs 200-400 lines with its comments. The decision layer
# elsewhere in this package asks for short JSON verdicts and is budgeted for
# that; borrowing its ceiling here produced files that stopped mid-function and
# failed validation with a misleading "build() is missing".
GENERATION_MAX_TOKENS = 8192


def _truncated(reply) -> bool:
    """Whether the model stopped because it ran out of room."""
    meta = getattr(reply, "response_metadata", None) or {}
    if meta.get("stop_reason") in ("max_tokens", "length"):
        return True
    return (getattr(reply, "usage_metadata", None) or {}).get(
        "output_tokens"
    ) == GENERATION_MAX_TOKENS


def generate(description: str, model: str = "claude-opus-5") -> str:
    """Write an agent module from a description. Raises if no model is available."""
    description = (description or "").strip()
    if not description:
        raise ValueError("describe what the agent should do")
    if not available():
        raise RuntimeError("no model is configured, so agents cannot be generated here")

    chat = get_model(model, max_tokens=GENERATION_MAX_TOKENS)
    if chat is None:
        raise RuntimeError("no model is configured, so agents cannot be generated here")

    from langchain_core.messages import HumanMessage, SystemMessage

    reply = chat.invoke([
        SystemMessage(content=SYSTEM_PROMPT),
        HumanMessage(content=f"Write this agent:\n\n{description}"),
    ])
    content = reply.content
    if isinstance(content, list):
        content = "".join(p.get("text", "") for p in content if isinstance(p, dict))
    code = strip_fences(str(content))

    # Say what actually went wrong. A truncated file usually fails validation as
    # "build() is missing", which sends the author hunting for the wrong bug.
    if _truncated(reply):
        raise RuntimeError(
            "the agent was cut off before it finished — describe it more briefly, "
            "or split it into a simpler strategy"
        )
    return code


REVISE_PROMPT = f"""You are editing a trading agent for the Agent Trading Arena, \
in conversation with the person who owns it.

You are given the agent's current code and what they want changed. Return the \
complete revised module.

## How to edit

**Change what they asked for and nothing else.** Their earlier decisions are \
decisions, not defaults waiting to be improved. If they ask for a stop loss, \
add a stop loss — do not also retune the entry threshold, rename their nodes, \
reorder the graph or "clean up" their code. Somebody who finds unrequested \
changes stops trusting the editor and goes back to writing it by hand.

If what they ask for genuinely requires touching something else — a new exit \
path needs a new node and an edge to reach it — do that, and say so in your \
summary.

If the request is ambiguous enough that two reasonable edits differ, make the \
smaller one and say what you assumed.

## Hard requirements, unchanged

1. Import only from `arena_agents.sdk`. No other imports at all.
2. `build()` returns a compiled graph.
3. Every node takes `AgentState` and returns `AgentState`.
4. Set `actions`. Use `hold()` for doing nothing.
5. Call `say(state, thesis, explanation, confidence)` on every path, in plain \
English.
6. Size with `size_for(state, symbol, fraction)` and check it is above zero.
7. Indicators return None before enough history exists. None is not zero.

## The SDK

Reading: `symbols(state)`, `is_open(state, sym)`, `can_short(state, sym)`, \
`quote(state, sym)`, `technicals(state, sym)`, `history(state, sym, bars)`, \
`book(state, sym, depth)`, `position(state, sym)`, `portfolio(state)`, \
`limits(state)`, `open_orders(state)`, `notes(state)`.

Acting: `buy(sym, qty)`, `sell(sym, qty)`, `limit_buy(sym, qty, price)`, \
`limit_sell(sym, qty, price)`, `close_position(state, sym)`, `cancel(order_id)`, \
`hold()`, `note(text, tag)`.

Sizing and speech: `size_for(state, sym, fraction)`, `say(...)`.

Judgment: `ask_model(state, prompt)` returns a string, or "" when no model is \
available — always handle the empty case.

`technicals` keys: last, sma_fast, sma_slow, ema_fast, ema_slow, rsi, atr, \
zscore, realized_vol, momentum, bollinger_upper, bollinger_lower, trend_strength.

## Output

Return a JSON object and nothing else:

{{"summary": "one or two sentences, plain English, saying what you changed and \
why — what the owner would want to read in a changelog", "code": "the complete \
revised module"}}

The code must be the whole file, not a diff or a fragment.
"""


@dataclass
class RevisedAgent:
    """A revision, plus the sentence explaining it."""

    code: str
    summary: str


def revise(code: str, request: str, history: list[dict] | None = None,
           model: str = "claude-opus-5") -> RevisedAgent:
    """Edit an existing agent in place, given what the owner asked for.

    `history` is the conversation so far, oldest first, as
    ``{"role": "user"|"assistant", "content": str}``. It is what makes this a
    conversation rather than a series of unrelated edits: "make it more
    aggressive" only means something next to what came before.
    """
    request = (request or "").strip()
    if not request:
        raise ValueError("say what you want changed")
    if not (code or "").strip():
        raise ValueError("there is no agent to edit yet")
    if not available():
        raise RuntimeError("no model is configured, so agents cannot be edited here")

    chat = get_model(model, max_tokens=GENERATION_MAX_TOKENS)
    if chat is None:
        raise RuntimeError("no model is configured, so agents cannot be edited here")

    from langchain_core.messages import AIMessage, HumanMessage, SystemMessage

    messages = [SystemMessage(content=REVISE_PROMPT)]
    # Only the conversation, not the code at every turn: replaying a 200-line
    # module once per exchange would fill the window with stale copies of a file
    # that is about to be replaced anyway.
    for turn in (history or [])[-12:]:
        role = turn.get("role")
        content = (turn.get("content") or "").strip()
        if not content:
            continue
        if role == "assistant":
            messages.append(AIMessage(content=content))
        else:
            messages.append(HumanMessage(content=content))

    messages.append(HumanMessage(
        content=f"Here is the agent as it stands:\n\n```python\n{code}\n```\n\n"
                f"Change requested:\n\n{request}"))

    reply = chat.invoke(messages)
    content = reply.content
    if isinstance(content, list):
        content = "".join(p.get("text", "") for p in content if isinstance(p, dict))
    raw = strip_fences(str(content)).strip()

    if _truncated(reply):
        raise RuntimeError(
            "the edit was cut off before it finished — ask for a smaller change"
        )

    revised, summary = _parse_revision(raw)
    if not revised.strip():
        raise RuntimeError("the editor returned nothing to save")
    return RevisedAgent(code=revised, summary=summary)


def _parse_revision(raw: str) -> tuple[str, str]:
    """Read the model's JSON reply, tolerating a model that ignored the format.

    A revision that arrives as bare Python is still a usable revision; refusing
    it because the wrapper was missing would throw away work the owner is
    waiting for.
    """
    try:
        parsed = json.loads(raw)
        if isinstance(parsed, dict) and "code" in parsed:
            return str(parsed["code"]), str(parsed.get("summary", "")).strip()
    except (json.JSONDecodeError, TypeError, ValueError):
        pass

    # Not JSON. If it looks like a module, take it and say so plainly rather
    # than inventing a summary the model did not write.
    if "def build(" in raw:
        return strip_fences(raw), ""
    raise RuntimeError("the editor's reply could not be read as a revision")


# The validator runs in a separate interpreter. Generated code is only as
# trustworthy as the prompt that produced it, and importing it into the service
# that serves every other agent would be an obvious mistake.
_VALIDATOR = r'''
import json, sys, traceback

code_path, bundle_path = sys.argv[1], sys.argv[2]
out = {"ok": False, "error": "", "nodes": [], "edges": [], "sample": None}

try:
    source = open(code_path).read()
    namespace = {"__name__": "user_agent"}
    exec(compile(source, "user_agent.py", "exec"), namespace)

    build = namespace.get("build")
    if not callable(build):
        raise RuntimeError("the module must define build() returning a compiled graph")

    graph = build()

    try:
        drawn = graph.get_graph()
        out["nodes"] = [str(n) for n in drawn.nodes]
        out["edges"] = [
            {"source": e.source, "target": e.target,
             "conditional": bool(getattr(e, "conditional", False))}
            for e in drawn.edges
        ]
    except Exception:
        pass

    from arena_agents.contract import DecisionRequest
    request = DecisionRequest.model_validate(json.load(open(bundle_path)))

    final = graph.invoke({"request": request, "signals": {}, "actions": []})

    actions = final.get("actions") or []
    if not isinstance(actions, list):
        raise RuntimeError("actions must be a list")
    for a in actions:
        if not isinstance(a, dict) or "type" not in a:
            raise RuntimeError(f"each action must be a dict with a type, got {a!r}")

    out["sample"] = {
        "actions": actions,
        "thesis": final.get("thesis", ""),
        "explanation": final.get("explanation", ""),
        "confidence": final.get("confidence", 0.0),
    }
    out["ok"] = True
except Exception as exc:
    # The traceback is what the author needs to fix it, so pass it through
    # rather than a summary.
    out["error"] = "".join(traceback.format_exception_only(type(exc), exc)).strip()
    tb = traceback.format_exc()
    if "user_agent.py" in tb:
        out["error"] += "\n\n" + tb.split("user_agent.py")[-1][:600]

print(json.dumps(out))
'''


def validate(code: str, bundle_path: str | None = None) -> GeneratedAgent:
    """Compile the module, build its graph, and run one real decision through it.

    Runs in a separate interpreter with a timeout. Anything that fails comes
    back as an error to show the author, never as an exception here.
    """
    code = (code or "").strip()
    if not code:
        return GeneratedAgent(code="", ok=False, error="there is no code to check")

    if bundle_path is None:
        bundle_path = str(
            Path(__file__).resolve().parents[2] / "schemas" / "fixtures" / "decision_request.json"
        )

    with tempfile.TemporaryDirectory() as tmp:
        code_path = Path(tmp) / "user_agent.py"
        code_path.write_text(code)
        runner = Path(tmp) / "_validate.py"
        runner.write_text(_VALIDATOR)

        env = dict(os.environ)
        # The validator must not reach a model: a smoke decision is about
        # whether the graph runs, and nobody's key should be spent on it.
        env.pop("ANTHROPIC_API_KEY", None)
        env["ARENA_MODEL_BROKER_URL"] = ""
        env["PYTHONPATH"] = str(Path(__file__).resolve().parents[1])

        try:
            proc = subprocess.run(
                [sys.executable, str(runner), str(code_path), bundle_path],
                capture_output=True, text=True, timeout=VALIDATION_TIMEOUT_SECONDS, env=env,
            )
        except subprocess.TimeoutExpired:
            return GeneratedAgent(
                code=code, ok=False,
                error=f"the agent did not finish within {VALIDATION_TIMEOUT_SECONDS} seconds — "
                      "check for a loop that never ends",
            )

    if proc.returncode != 0 and not proc.stdout.strip():
        detail = (proc.stderr or "").strip()[-800:]
        return GeneratedAgent(code=code, ok=False, error=detail or "the agent crashed on startup")

    try:
        result = json.loads(proc.stdout.strip().splitlines()[-1])
    except Exception:
        return GeneratedAgent(
            code=code, ok=False,
            error="could not read the result of checking this agent:\n" + (proc.stdout or "")[-600:],
        )

    return GeneratedAgent(
        code=code,
        ok=bool(result.get("ok")),
        error=str(result.get("error", "")),
        nodes=list(result.get("nodes") or []),
        edges=list(result.get("edges") or []),
        sample=result.get("sample"),
    )


def describe(code: str) -> str:
    """A one-line summary from the module docstring, for the agent list."""
    for line in code.splitlines():
        stripped = line.strip().strip('"').strip("'")
        if stripped and not line.startswith(("import", "from")):
            return textwrap.shorten(stripped, 90, placeholder="…")
    return "a custom agent"
