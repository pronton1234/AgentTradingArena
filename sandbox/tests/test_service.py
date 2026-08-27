"""The HTTP surface.

Small on purpose. What matters is that a failed decision is a 200 with a reason
in it, not a 500 — the platform needs to tell the author what went wrong, and an
exception carries none of that.
"""

from __future__ import annotations

import pytest
from fastapi.testclient import TestClient

from conftest import GOOD_AGENT


@pytest.fixture(scope="module")
def client():
    from arena_sandbox import service

    with TestClient(service.app) as c:
        yield c
    service.pools.close()


def test_health_says_what_it_can_do(client):
    body = client.get("/health").json()
    assert body["status"] == "ok"
    assert body["workers"] >= 1
    assert body["timeout_seconds"] > 0


def test_running_a_real_agent(client):
    r = client.post("/run", json={"code": GOOD_AGENT, "request": {}})
    assert r.status_code == 200
    body = r.json()
    assert body["ok"], body["error"]
    assert body["decision"]["actions"]


def test_a_failed_decision_is_a_200_with_the_reason(client):
    # Not a 500. Somebody's agent crashing is an ordinary outcome, and the
    # author needs the traceback rather than an HTTP status.
    r = client.post("/run", json={"code": "def build(): raise ValueError('boom')"})
    assert r.status_code == 200
    body = r.json()
    assert not body["ok"]
    assert "boom" in body["error"]


def test_hostile_code_is_a_200_with_a_refusal(client):
    r = client.post("/run", json={"code": 'import socket\nsocket.socket()\ndef build(): pass'})
    assert r.status_code == 200
    assert not r.json()["ok"]
    assert "socket" in r.json()["error"]


def test_a_caller_cannot_extend_the_timeout_beyond_the_services_ceiling(client):
    from arena_sandbox import service

    r = client.post("/run", json={"code": GOOD_AGENT, "timeout_seconds": 9999})
    assert r.status_code == 200
    pool = service.pools._pools[service.pools._next - 1]
    assert pool._config.wall_clock_seconds <= service.WALL_CLOCK


def test_missing_code_is_refused_by_validation(client):
    assert client.post("/run", json={}).status_code == 422
