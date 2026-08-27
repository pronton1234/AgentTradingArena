"""The LLM layer.

Every agent has a deterministic core that computes its signals and proposes an
action. The LLM sits *above* that: it can inspect the market with the same tools,
then confirm, resize, or veto the proposal, and it writes the natural-language
explanation that the arena streams to the reasoning feed.

Arranging it this way rather than "LLM decides everything" is what makes the
project runnable. A two-year hourly backtest is ~17,000 decisions; consulting a
model on every one costs hundreds of dollars and takes days. With a deterministic
core the backtest always runs, always reproduces, and the LLM is sampled — while
the live arena, where there are 120 decisions an hour rather than 17,000, calls
it every tick.

It is also the more defensible design on its own terms. An LLM asked to do
arithmetic on 200 bars of OHLCV will occasionally get the arithmetic wrong; an
LLM asked "the momentum signal is +3.2% and you are flat, does that still make
sense given what else you can see?" is being asked something it is actually good
at.

Every failure path falls back to the deterministic proposal. A model outage, a
malformed response, a timeout — none of them stop an agent from trading.
"""

from __future__ import annotations

import logging
import os
from typing import Any, Literal

from pydantic import BaseModel, Field

log = logging.getLogger(__name__)

# Model diversity is deliberate. If every agent runs the same model they tend to
# reach the same conclusion at the same moment, which makes for a boring arena
# and a misleading one — correlated agents look like a consensus rather than
# what they are, one model's opinion counted several times.
DEFAULT_MODELS = {
    "momentum": "claude-opus-5",
    "contrarian": "claude-sonnet-5",
    "market_maker": "claude-haiku-4-5-20251001",
    "event_binary": "claude-opus-5",
}

# How many tool-use rounds the model gets before it must answer.
#
# Two, not four. Measured on a live arena: four rounds took 55 seconds, which is
# longer than the 30-second tick — the orchestrator cancels the call, the agent
# forfeits its turn, and the LLM layer is decorative. Almost all of the value is
# in the first round or two anyway (check the position, check the limits); past
# that the model is re-reading what it already has.
MAX_TOOL_ITERATIONS = 2


class Verdict(BaseModel):
    """What the LLM returns after reviewing the deterministic proposal."""

    action: Literal["buy", "sell", "hold"] = Field(
        description="What to do now. 'hold' means take no position action this tick."
    )
    size_multiplier: float = Field(
        default=1.0,
        ge=0.0,
        le=1.5,
        description=(
            "Scale the proposed size. 1.0 keeps it, 0.0 cancels the trade, "
            "1.5 is the most you may add."
        ),
    )
    thesis: str = Field(
        description=(
            "One short sentence in plain English: what you think is happening in "
            "this market right now. Written for a reader who has never traded."
        )
    )
    explanation: str = Field(
        description=(
            "Two sentences at most, under 260 characters, in plain English a "
            "curious non-trader can follow. Say what you saw and what you did "
            "about it. No jargon: not 'adverse selection', 'regime', 'bps', "
            "'sigma', 'alpha' or 'liquidity provision' — say 'I would only get "
            "filled when the price is about to move against me', 'the gap is "
            "too small to cover costs', and so on."
        )
    )
    confidence: float = Field(default=0.5, ge=0.0, le=1.0)
    note: str = Field(
        default="",
        description="Optional lesson to remember for later ticks. Empty if nothing to add.",
    )


def available() -> bool:
    """Whether an LLM can be consulted at all."""
    return bool(os.environ.get("ANTHROPIC_API_KEY"))


def get_model(name: str, max_tokens: int = 2048):
    """Build a chat model, or return None if the LLM layer is unavailable.

    Returning None rather than raising is intentional: no API key is a normal
    configuration for this project, not an error. Everything still runs.

    No `temperature`. The current Claude models reject it — the API answers
    `400: temperature is deprecated for this model` — and because every LLM
    failure here falls back to the deterministic decision, that 400 is invisible
    from the outside: the arena runs, the agents trade, and `used_llm` is
    quietly false forever. Diversity between agents comes from their graph
    shapes and their models, which is where it belongs; a sampling knob was
    never doing the work.

    `max_tokens` defaults to a verdict-sized budget. Callers that ask for whole
    modules rather than short JSON must raise it, or they get a file that stops
    mid-function.
    """
    if not available():
        return None
    try:
        from langchain_anthropic import ChatAnthropic

        return ChatAnthropic(model=name, max_tokens=max_tokens)
    except Exception as exc:  # pragma: no cover - depends on the environment
        log.warning("LLM unavailable (%s); falling back to deterministic decisions", exc)
        return None


SYSTEM_TEMPLATE = """You are {agent_name}, an autonomous trading agent competing in a live arena against other agents.

Your strategy is **{strategy}**: {personality}

You are reviewing a proposal your own deterministic signal engine has produced. \
It is usually right about the arithmetic. Your job is to catch what arithmetic \
cannot see: a market that is closed, a position you already hold, a run of \
losses that suggests the regime changed, another agent's behaviour worth \
reacting to, or a size that is reckless given your remaining capital.

Rules that are not negotiable:
- The platform enforces risk limits server-side. Proposing something beyond them \
wastes your turn; check them with get_risk_limits if unsure.
- You are trading paper money on real prices. Losses are real for your ranking.
- Do not propose a trade in a market that is closed.
- Prefer 'hold' to a marginal trade. Costs are real: you pay the spread, a fee, \
and market impact on every fill.

You are on a clock: the market advances whether or not you answer, and a slow \
decision is a missed one. Look up at most one or two things that would actually \
change your mind, then give your verdict.

Your thesis and explanation are shown live on a public dashboard to people who \
have never traded. Write them the way you would explain the decision to a smart \
friend over coffee: short, concrete, no trading jargon. Say "the gap between the \
buy and sell price is too small to be worth it", not "the spread is below \
transaction costs"."""

PERSONALITIES = {
    "momentum": (
        "you buy strength and sell weakness, believing trends persist longer than "
        "most people expect. Your risk is being late — buying the top of an "
        "exhausted move."
    ),
    "contrarian": (
        "you fade extremes, believing price reverts to its mean. Your risk is "
        "catching a falling knife — a 'dislocation' that is actually a repricing."
    ),
    "market_maker": (
        "you quote both sides and earn the spread, staying as close to flat as you "
        "can. Your risk is adverse selection — being filled only when the market "
        "is about to move against you."
    ),
    "event_binary": (
        "you trade binary outcome contracts, where price is the market's implied "
        "probability. You buy when you believe the true probability differs from "
        "the quoted one. Your risk is overconfidence in your own estimate."
    ),
}


def consult(
    model_name: str,
    agent_name: str,
    strategy: str,
    proposal: dict[str, Any],
    tools: list,
) -> Verdict | None:
    """Run a short tool-using loop and return the model's verdict.

    Returns None on any failure, which the caller treats as "keep the
    deterministic proposal".
    """
    model = get_model(model_name)
    if model is None:
        return None

    try:
        from langchain_core.messages import HumanMessage, SystemMessage, ToolMessage

        # Read-only tools only. The model influences the trade through its
        # verdict, not by reaching around the deterministic layer to place
        # orders itself — that keeps one decision path and one place where
        # sizing happens.
        readonly = [t for t in tools if not t.name.startswith(("place_", "cancel_", "write_"))]
        by_name = {t.name: t for t in readonly}

        system = SYSTEM_TEMPLATE.format(
            agent_name=agent_name,
            strategy=strategy,
            personality=PERSONALITIES.get(strategy, "you trade on your own judgment."),
        )
        messages: list[Any] = [
            SystemMessage(content=system),
            HumanMessage(
                content=(
                    "Your signal engine proposes:\n"
                    f"{proposal}\n\n"
                    "Investigate with the tools if it would change your mind, then "
                    "give your verdict."
                )
            ),
        ]

        with_tools = model.bind_tools(readonly)
        for _ in range(MAX_TOOL_ITERATIONS):
            reply = with_tools.invoke(messages)
            messages.append(reply)
            calls = getattr(reply, "tool_calls", None) or []
            if not calls:
                break
            for call in calls:
                tool = by_name.get(call["name"])
                if tool is None:
                    result = f"no such tool: {call['name']}"
                else:
                    try:
                        result = tool.invoke(call.get("args", {}))
                    except Exception as exc:
                        # A tool error is information for the model, not a
                        # reason to abandon the decision.
                        result = f"tool error: {exc}"
                messages.append(ToolMessage(content=str(result), tool_call_id=call["id"]))

        messages.append(
            HumanMessage(content="Now give your final verdict in the required format.")
        )
        return model.with_structured_output(Verdict).invoke(messages)

    except Exception as exc:
        log.warning("LLM consult failed for %s: %s", agent_name, exc)
        return None
