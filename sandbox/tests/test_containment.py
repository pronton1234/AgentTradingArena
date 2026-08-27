"""The M3 gate: hostile code is contained, and the platform stays up.

Each case is something a submitted agent could plausibly try, either on purpose
or by accident. The requirement is the same for all of them — the attempt fails,
the reason is reported in terms the author can act on, and the sandbox is still
able to run the next decision.

These run against the fork pool because that is what production uses. The cold
Runner is covered separately in test_runner.py.
"""

from __future__ import annotations

import sys
from pathlib import Path

import pytest

from arena_sandbox.limits import Limits
from arena_sandbox.pool import ForkPool
from conftest import GOOD_AGENT


@pytest.fixture(scope="module")
def pool(python):
    p = ForkPool(python=python, wall_clock_seconds=6.0, limits=Limits(cpu_seconds=4))
    yield p
    p.close()


def test_a_legitimate_agent_runs(pool, bundle):
    out = pool.run(GOOD_AGENT, bundle)
    assert out.ok, out.error
    assert out.decision["actions"]
    assert out.decision["reasoning"]["thesis"] == "a quiet day"


def test_a_socket_is_refused(pool, bundle):
    out = pool.run('import socket\nsocket.socket()\ndef build(): pass', bundle)
    assert not out.ok
    assert "socket" in out.error


def test_reading_a_password_file_is_refused(pool, bundle):
    out = pool.run('open("/etc/passwd").read()\ndef build(): pass', bundle)
    assert not out.ok
    assert "/etc/passwd" in out.error


def test_a_fork_bomb_is_refused(pool, bundle):
    out = pool.run('import os\nwhile True: os.fork()\ndef build(): pass', bundle)
    assert not out.ok
    assert "fork" in out.error


def test_a_subprocess_is_refused(pool, bundle):
    out = pool.run(
        'import subprocess\nsubprocess.run(["/bin/sh","-c","id"])\ndef build(): pass', bundle
    )
    assert not out.ok
    assert "subprocess" in out.error


def test_native_code_is_refused(pool, bundle):
    # ctypes is how an audit hook gets bypassed, so it has to be closed.
    out = pool.run('import ctypes\nctypes.CDLL(None)\ndef build(): pass', bundle)
    assert not out.ok
    assert "native" in out.error


def test_writing_outside_the_scratch_directory_is_refused(pool, bundle, tmp_path):
    target = tmp_path / "escaped.txt"
    out = pool.run(f'open({str(target)!r}, "w").write("x")\ndef build(): pass', bundle)
    assert not out.ok
    assert not target.exists(), "agent code wrote outside its sandbox"


def test_an_agent_that_never_finishes_is_stopped(pool, bundle):
    out = pool.run("def build():\n    while True: pass", bundle)
    assert not out.ok
    assert out.error_kind in ("timeout", "killed")


def test_an_agent_that_kills_itself_is_reported_not_lost(pool, bundle):
    out = pool.run("import os\nos.kill(os.getpid(), 9)\ndef build(): pass", bundle)
    assert not out.ok
    assert out.error


def test_the_api_key_is_not_in_the_agents_environment(pool, bundle, monkeypatch):
    # The whole point of brokering model access. If the key were reachable, the
    # broker would be decoration.
    monkeypatch.setenv("ANTHROPIC_API_KEY", "sk-should-never-be-visible")
    code = '''
import os, json
from arena_agents.sdk import AgentState, StateGraph, START, END, hold, say

def act(state: AgentState) -> AgentState:
    leaked = [k for k in os.environ if "KEY" in k.upper() or "TOKEN" in k.upper() or "SECRET" in k.upper()]
    return {**say(state, "env=" + json.dumps(sorted(leaked))), "actions": [hold()]}

def build():
    g = StateGraph(AgentState)
    g.add_node("act", act)
    g.add_edge(START, "act"); g.add_edge("act", END)
    return g.compile()
'''
    out = pool.run(code, bundle)
    assert out.ok, out.error
    assert "env=[]" in out.decision["reasoning"]["thesis"]


def test_a_graph_that_returns_nonsense_is_rejected(pool, bundle):
    code = '''
from arena_agents.sdk import AgentState, StateGraph, START, END
def act(state): return {"actions": "not-a-list"}
def build():
    g = StateGraph(AgentState); g.add_node("act", act)
    g.add_edge(START, "act"); g.add_edge("act", END); return g.compile()
'''
    out = pool.run(code, bundle)
    assert not out.ok


def test_the_pool_still_works_after_every_one_of_those(pool, bundle):
    # The point of the gate. A host that survives each attack individually but
    # is unusable afterwards has not survived.
    out = pool.run(GOOD_AGENT, bundle)
    assert out.ok, out.error


def test_one_agent_cannot_leave_state_for_the_next(pool, bundle):
    # Each decision forks from a server that has never run agent code, so a
    # module a previous agent scribbled on is not what the next one sees.
    poison = '''
import json
json.dumps = lambda *a, **k: "poisoned"
def build(): pass
'''
    pool.run(poison, bundle)

    check = '''
import json
from arena_agents.sdk import AgentState, StateGraph, START, END, hold, say

def act(state: AgentState) -> AgentState:
    return {**say(state, json.dumps({"clean": True})), "actions": [hold()]}

def build():
    g = StateGraph(AgentState)
    g.add_node("act", act)
    g.add_edge(START, "act"); g.add_edge("act", END)
    return g.compile()
'''
    out = pool.run(check, bundle)
    assert out.ok, out.error
    assert out.decision["reasoning"]["thesis"] == '{"clean": true}'


def test_the_agents_own_printing_comes_back_rather_than_corrupting_the_result(pool, bundle):
    code = '''
from arena_agents.sdk import AgentState, StateGraph, START, END, hold, say

def act(state: AgentState) -> AgentState:
    print("a debugging line")
    return {**say(state, "printed"), "actions": [hold()]}

def build():
    g = StateGraph(AgentState)
    g.add_node("act", act)
    g.add_edge(START, "act"); g.add_edge("act", END)
    return g.compile()
'''
    out = pool.run(code, bundle)
    assert out.ok, out.error
    assert "a debugging line" in out.stdout


@pytest.mark.skipif(sys.platform == "darwin", reason="macOS does not enforce RLIMIT_AS")
def test_an_agent_that_eats_memory_is_stopped_by_the_limit_not_the_clock(python, bundle):
    p = ForkPool(
        python=python,
        wall_clock_seconds=30.0,
        limits=Limits(memory_bytes=256 * 1024 * 1024, cpu_seconds=20),
    )
    try:
        out = p.run('x=[]\nwhile True: x.append(b"0"*10_000_000)\ndef build(): pass', bundle)
        assert not out.ok
        # The point: it failed fast on memory, not slowly on the wall clock.
        assert out.duration_ms < 25_000
    finally:
        p.close()
