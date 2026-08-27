"""The authoring endpoints behind the in-browser editor.

Generation needs a model and is exercised by hand; these cover the parts that
must work every time — validation, graph shape, and the error paths a user will
actually hit while editing.
"""

from __future__ import annotations

from fastapi.testclient import TestClient

from arena_agents.authoring import WORKED_EXAMPLE
from arena_agents.server import app

client = TestClient(app)

BROKEN = "def build(:\n    pass"
NO_BUILD = "x = 1\n"


def test_validating_good_code_returns_the_graph_and_a_sample_decision():
    r = client.post("/author/validate", json={"code": WORKED_EXAMPLE})
    assert r.status_code == 200
    body = r.json()
    assert body["ok"], body["error"]
    assert "observe" in body["nodes"]
    assert body["edges"]
    assert body["sample"]["thesis"]
    assert "Breakout" in body["summary"]


def test_validating_broken_code_is_a_200_with_the_error_in_it():
    # The editor needs to render the error next to the code. A 500 would give
    # the user a stack trace from the wrong process.
    r = client.post("/author/validate", json={"code": BROKEN})
    assert r.status_code == 200
    body = r.json()
    assert not body["ok"]
    assert "SyntaxError" in body["error"]
    assert body["sample"] is None


def test_missing_build_is_reported_plainly():
    body = client.post("/author/validate", json={"code": NO_BUILD}).json()
    assert not body["ok"]
    assert "build()" in body["error"]


def test_the_graph_endpoint_draws_posted_code():
    body = client.post("/author/graph", json={"code": WORKED_EXAMPLE}).json()
    assert body["ok"]
    assert "__start__" in body["nodes"]
    assert any(e["conditional"] for e in body["edges"])


def test_the_graph_endpoint_survives_code_that_does_not_run():
    body = client.post("/author/graph", json={"code": BROKEN}).json()
    assert not body["ok"]
    assert body["nodes"] == []
    assert body["error"]


def test_empty_code_is_rejected_not_crashed():
    body = client.post("/author/validate", json={"code": ""}).json()
    assert not body["ok"]
    assert body["error"]


def test_generate_without_a_model_says_so_instead_of_failing_obscurely(monkeypatch):
    monkeypatch.delenv("ANTHROPIC_API_KEY", raising=False)
    r = client.post("/author/generate", json={"description": "buy low, sell high"})
    assert r.status_code == 503
    assert "no model" in r.json()["error"]


def test_generate_with_an_empty_description_is_a_400(monkeypatch):
    monkeypatch.setenv("ANTHROPIC_API_KEY", "not-a-real-key")
    r = client.post("/author/generate", json={"description": "   "})
    assert r.status_code == 400


def test_the_built_in_strategies_still_render():
    # The authoring routes must not have disturbed the existing endpoint the
    # live dashboard uses.
    body = client.get("/graph/momentum").json()
    assert body["nodes"]
    assert body["edges"]
