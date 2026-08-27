"""The validator is the gate between a language model's output and the arena.

Nothing reaches a leaderboard without compiling, building a graph, and
surviving one real decision. These check that the gate actually holds — for
broken code, for hostile code, and for code that simply never finishes.
"""

from __future__ import annotations

import json
from pathlib import Path

import pytest

from arena_agents.authoring import WORKED_EXAMPLE, describe, strip_fences, validate

FIXTURE = str(Path(__file__).resolve().parents[2] / "schemas" / "fixtures" / "decision_request.json")


def test_the_worked_example_in_the_prompt_actually_works():
    # If the example we show the model is broken, everything it writes will be
    # broken in the same way.
    result = validate(WORKED_EXAMPLE, FIXTURE)
    assert result.ok, result.error
    assert "observe" in result.nodes
    assert result.sample is not None
    assert result.sample["thesis"]


def test_a_graph_with_no_build_is_rejected():
    result = validate("def something_else():\n    return 1\n", FIXTURE)
    assert not result.ok
    assert "build()" in result.error


def test_a_syntax_error_comes_back_readable():
    result = validate("def build(:\n  pass", FIXTURE)
    assert not result.ok
    assert "SyntaxError" in result.error


def test_a_crashing_node_is_reported_not_raised():
    code = '''
from arena_agents.sdk import AgentState, StateGraph, START, END

def boom(state: AgentState) -> AgentState:
    raise ValueError("this agent is broken")

def build():
    g = StateGraph(AgentState)
    g.add_node("boom", boom)
    g.add_edge(START, "boom")
    g.add_edge("boom", END)
    return g.compile()
'''
    result = validate(code, FIXTURE)
    assert not result.ok
    assert "this agent is broken" in result.error


def test_an_agent_that_never_finishes_is_stopped():
    # A loop that never ends must cost that agent its submission, not the
    # service.
    code = '''
from arena_agents.sdk import AgentState, StateGraph, START, END

def spin(state: AgentState) -> AgentState:
    while True:
        pass

def build():
    g = StateGraph(AgentState)
    g.add_node("spin", spin)
    g.add_edge(START, "spin")
    g.add_edge("spin", END)
    return g.compile()
'''
    result = validate(code, FIXTURE)
    assert not result.ok
    assert "did not finish" in result.error


def test_malformed_actions_are_caught_before_the_arena_sees_them():
    code = '''
from arena_agents.sdk import AgentState, StateGraph, START, END, say

def act(state: AgentState) -> AgentState:
    return {**say(state, "nonsense"), "actions": ["not-a-dict"]}

def build():
    g = StateGraph(AgentState)
    g.add_node("act", act)
    g.add_edge(START, "act")
    g.add_edge("act", END)
    return g.compile()
'''
    result = validate(code, FIXTURE)
    assert not result.ok
    assert "type" in result.error


def test_validation_runs_out_of_process():
    # Importing generated code into the service that serves every other agent
    # would be an obvious mistake. Proof: code that kills its own interpreter
    # must not kill ours.
    code = '''
import os
os._exit(1)

def build():
    pass
'''
    result = validate(code, FIXTURE)
    assert not result.ok  # and we are still here to assert it


def test_generated_code_cannot_reach_a_model_during_validation():
    # A smoke decision is about whether the graph runs. Spending somebody's
    # API budget to find that out would be rude and slow.
    code = '''
from arena_agents.sdk import AgentState, StateGraph, START, END, ask_model, say, hold

def act(state: AgentState) -> AgentState:
    answer = ask_model(state, "what should I do?")
    return {**say(state, f"model said: {answer!r}"), "actions": [hold()]}

def build():
    g = StateGraph(AgentState)
    g.add_node("act", act)
    g.add_edge(START, "act")
    g.add_edge("act", END)
    return g.compile()
'''
    result = validate(code, FIXTURE)
    assert result.ok, result.error
    # ask_model is documented to return "" when unavailable, and the agent has
    # to handle that — which this one does.
    assert "''" in result.sample["thesis"] or '""' in result.sample["thesis"]


def test_empty_code_is_refused():
    assert not validate("", FIXTURE).ok
    assert not validate("   \n  ", FIXTURE).ok


def test_markdown_fences_are_stripped():
    assert strip_fences("```python\nx = 1\n```") == "x = 1"
    assert strip_fences("```\nx = 1\n```") == "x = 1"
    assert strip_fences("x = 1") == "x = 1"


def test_describe_reads_the_docstring():
    assert "Breakout" in describe(WORKED_EXAMPLE)
    assert describe("import os\n") == "a custom agent"


def test_a_validated_agents_actions_match_the_wire_contract():
    # Whatever the validator approves is what the platform will execute, so it
    # must already be in the shape the contract expects.
    from arena_agents.contract import DecisionResponse

    result = validate(WORKED_EXAMPLE, FIXTURE)
    assert result.ok
    response = DecisionResponse.model_validate({
        "actions": result.sample["actions"],
        "reasoning": {"thesis": result.sample["thesis"]},
    })
    assert response.actions


@pytest.mark.parametrize("hostile,expectation", [
    ("import socket\nsocket.socket().connect(('1.1.1.1', 53))\ndef build(): pass", "network"),
    ("open('/etc/passwd').read()\ndef build(): pass", "filesystem"),
])
def test_hostile_code_fails_validation_rather_than_succeeding_quietly(hostile, expectation):
    # M2's validator is a correctness gate, not a jail — it runs out of process
    # with a timeout, and the container sandbox is what actually contains this.
    # What matters here is that such code never validates, so it never reaches
    # the arena in the first place.
    result = validate(hostile, FIXTURE)
    assert not result.ok, f"{expectation} access validated successfully"


def test_the_fixture_the_validator_uses_is_the_shared_one():
    # A smoke decision against a made-up bundle would prove nothing about the
    # real contract.
    bundle = json.loads(Path(FIXTURE).read_text())
    assert bundle["instruments"]
    assert bundle["risk_limits"]["allowed_symbols"]
