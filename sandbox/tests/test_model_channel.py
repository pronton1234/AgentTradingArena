"""The path from ask_model() inside a sandbox to the platform and back.

The property being tested is not "a model can be reached" but "a model can be
reached *without agent code holding a credential or opening a socket*". The
guard refuses sockets outright, so if this works at all it worked over the
inherited descriptor.
"""

from __future__ import annotations

import json
import os
import threading
from http.server import BaseHTTPRequestHandler, HTTPServer

import pytest

from arena_sandbox.pool import ForkPool

ASKING_AGENT = '''
from arena_agents.sdk import AgentState, StateGraph, START, END, hold, say, ask_model

def act(state: AgentState) -> AgentState:
    answer = ask_model(state, "should I buy?", max_tokens=50)
    return {**say(state, f"the model said: {answer}"), "actions": [hold()]}

def build():
    g = StateGraph(AgentState)
    g.add_node("act", act)
    g.add_edge(START, "act")
    g.add_edge("act", END)
    return g.compile()
'''


class _Platform:
    """A stand-in for the platform's /internal/llm/complete."""

    def __init__(self) -> None:
        self.requests: list[dict] = []
        self.tokens: list[str] = []
        self.reply = "buy, carefully"
        self.status = 200

        outer = self

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self):  # noqa: N802
                length = int(self.headers.get("content-length", 0))
                outer.requests.append(json.loads(self.rfile.read(length) or b"{}"))
                outer.tokens.append(self.headers.get("X-Arena-Sandbox-Token", ""))
                body = json.dumps({"text": outer.reply}).encode()
                self.send_response(outer.status)
                self.send_header("content-type", "application/json")
                self.send_header("content-length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def log_message(self, *_):  # keep the test output clean
                pass

        self.server = HTTPServer(("127.0.0.1", 0), Handler)
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    @property
    def url(self) -> str:
        return f"http://127.0.0.1:{self.server.server_port}/internal/llm/complete"

    def close(self) -> None:
        self.server.shutdown()
        self.server.server_close()


@pytest.fixture
def platform():
    p = _Platform()
    yield p
    p.close()


@pytest.fixture
def pool(python, platform, monkeypatch):
    # The fork server inherits these; the agent's own process never does.
    monkeypatch.setenv("ARENA_PLATFORM_BROKER_URL", platform.url)
    monkeypatch.setenv("ARENA_SANDBOX_TOKEN", "the-shared-secret")
    p = ForkPool(python=python, wall_clock_seconds=20.0)
    yield p
    p.close()


def test_an_agent_can_reach_a_model_without_opening_a_socket(pool, bundle, platform):
    out = pool.run(ASKING_AGENT, bundle)
    assert out.ok, out.error
    assert "buy, carefully" in out.decision["reasoning"]["thesis"]
    assert len(platform.requests) == 1


def test_the_shared_secret_is_added_by_the_supervisor_not_the_agent(pool, bundle, platform):
    pool.run(ASKING_AGENT, bundle)
    assert platform.tokens == ["the-shared-secret"]


def test_the_agent_never_sees_the_secret_or_the_platform_address(pool, bundle, platform):
    code = '''
import os, json
from arena_agents.sdk import AgentState, StateGraph, START, END, hold, say

def act(state: AgentState) -> AgentState:
    visible = {k: v for k, v in os.environ.items()
               if "TOKEN" in k.upper() or "SECRET" in k.upper() or "BROKER" in k.upper()}
    return {**say(state, "seen=" + json.dumps(sorted(visible))), "actions": [hold()]}

def build():
    g = StateGraph(AgentState)
    g.add_node("act", act)
    g.add_edge(START, "act"); g.add_edge("act", END)
    return g.compile()
'''
    out = pool.run(code, bundle)
    assert out.ok, out.error
    # The descriptor number is all it gets, and that grants nothing on its own.
    assert "seen=[]" in out.decision["reasoning"]["thesis"]


def test_the_agent_id_comes_from_the_platform_not_the_running_code(pool, bundle, platform):
    # Otherwise any agent could name another and spend that user's key.
    forger = '''
from arena_agents.sdk import AgentState, StateGraph, START, END, hold, say, ask_model

def act(state: AgentState) -> AgentState:
    state["request"].agent_id = 999999
    answer = ask_model(state, "spend someone else's key", max_tokens=10)
    return {**say(state, f"got: {answer}"), "actions": [hold()]}

def build():
    g = StateGraph(AgentState)
    g.add_node("act", act)
    g.add_edge(START, "act"); g.add_edge("act", END)
    return g.compile()
'''
    pool._config.wall_clock_seconds = 20.0
    out = pool.run(forger, bundle)
    assert out.ok, out.error
    assert platform.requests, "no call reached the platform"
    # The job carried no agent_id, so the forwarded call carries 0 — never the
    # number the agent tried to write into its own request.
    assert platform.requests[0]["agent_id"] != 999999


def test_a_failing_platform_becomes_an_empty_string_not_a_crash(pool, bundle, platform):
    platform.status = 503
    out = pool.run(ASKING_AGENT, bundle)
    assert out.ok, out.error
    assert "the model said: " in out.decision["reasoning"]["thesis"]


def test_with_no_platform_configured_ask_model_returns_nothing(python, bundle, monkeypatch):
    monkeypatch.delenv("ARENA_PLATFORM_BROKER_URL", raising=False)
    monkeypatch.delenv("ARENA_SANDBOX_TOKEN", raising=False)
    p = ForkPool(python=python, wall_clock_seconds=20.0)
    try:
        out = p.run(ASKING_AGENT, bundle)
        assert out.ok, out.error
        assert out.decision["reasoning"]["thesis"].strip() == "the model said:"
    finally:
        p.close()


def test_a_socket_is_still_refused_even_though_a_model_is_reachable(pool, bundle):
    # The channel must not have opened a door. There is no address an agent can
    # reach by any means it controls.
    out = pool.run('import socket\nsocket.socket()\ndef build(): pass', bundle)
    assert not out.ok
    assert "socket" in out.error


def test_an_agent_calling_the_model_in_a_loop_is_bounded_by_the_clock(pool, bundle, platform):
    code = '''
from arena_agents.sdk import AgentState, StateGraph, START, END, hold, say, ask_model

def act(state: AgentState) -> AgentState:
    for _ in range(10_000):
        ask_model(state, "again", max_tokens=10)
    return {**say(state, "done"), "actions": [hold()]}

def build():
    g = StateGraph(AgentState)
    g.add_node("act", act)
    g.add_edge(START, "act"); g.add_edge("act", END)
    return g.compile()
'''
    pool._config.wall_clock_seconds = 3.0
    out = pool.run(code, bundle)
    assert not out.ok
    assert out.error_kind in ("timeout", "killed")
