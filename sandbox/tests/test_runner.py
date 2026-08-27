"""The cold path and the pieces underneath it."""

from __future__ import annotations

import os

import pytest

from arena_sandbox.guard import SandboxViolation, system_roots
from arena_sandbox.limits import Limits, clean_environment
from arena_sandbox.pool import ForkPool
from arena_sandbox.runner import Outcome, Runner
from conftest import GOOD_AGENT


def test_the_cold_runner_runs_an_agent(python, bundle):
    # Slower than the pool, and the fallback when a fork server cannot be used.
    out = Runner(python=python, wall_clock_seconds=30.0).run(GOOD_AGENT, bundle)
    assert out.ok, out.error
    assert out.decision["actions"]


def test_the_cold_runner_contains_hostile_code_too(python, bundle):
    out = Runner(python=python, wall_clock_seconds=20.0).run(
        'import socket\nsocket.socket()\ndef build(): pass', bundle
    )
    assert not out.ok
    assert "socket" in out.error


def test_a_runner_never_raises_however_broken_the_request(python):
    # The caller is the arena. A sandbox that throws can stop a session, which
    # is the one thing it exists to prevent. What comes back may be a success or
    # a failure — an empty request is legitimately valid, since every field of
    # DecisionRequest has a default — but it is always an Outcome.
    runner = Runner(python=python, wall_clock_seconds=10.0)
    for request in ({}, {"nonsense": object()}, None, {"instruments": "not a list"}):
        out = runner.run(GOOD_AGENT, request)  # type: ignore[arg-type]
        assert isinstance(out, Outcome)
        assert out.ok or out.error, "a failure must say why"


def test_a_missing_interpreter_is_reported_not_raised(bundle):
    out = Runner(python="/nonexistent/python", wall_clock_seconds=5.0).run(GOOD_AGENT, bundle)
    assert not out.ok
    assert out.error_kind == "spawn_failed"


def test_empty_code_is_refused(python, bundle):
    out = Runner(python=python, wall_clock_seconds=10.0).run("   ", bundle)
    assert not out.ok
    assert out.error_kind == "empty"


# --- environment -----------------------------------------------------------


def test_the_environment_is_an_allowlist_not_a_denylist():
    # The threat is not a variable we thought of and removed; it is the one a
    # future deployment adds.
    env = clean_environment({
        "PATH": "/usr/bin",
        "ANTHROPIC_API_KEY": "sk-secret",
        "AWS_SECRET_ACCESS_KEY": "aws",
        "DATABASE_URL": "postgres://",
        "SOME_FUTURE_TOKEN": "whatever",
        "HOME": "/root",
    })
    assert env["PATH"] == "/usr/bin"
    for leaked in ("ANTHROPIC_API_KEY", "AWS_SECRET_ACCESS_KEY", "DATABASE_URL",
                   "SOME_FUTURE_TOKEN", "HOME"):
        assert leaked not in env


def test_the_child_never_writes_bytecode_or_buffers_its_result():
    env = clean_environment({"PATH": "/usr/bin"})
    assert env["PYTHONDONTWRITEBYTECODE"] == "1"
    assert env["PYTHONUNBUFFERED"] == "1"


def test_the_broker_url_is_the_only_address_the_agent_is_given(python):
    runner = Runner(python=python, broker_url="http://broker.invalid/complete")
    extra = runner._extra_env("/tmp/scratch")
    assert extra["ARENA_MODEL_BROKER_URL"] == "http://broker.invalid/complete"
    addresses = [v for k, v in extra.items() if "://" in str(v)]
    assert addresses == ["http://broker.invalid/complete"]


def test_no_broker_means_no_broker_variable(python):
    assert "ARENA_MODEL_BROKER_URL" not in Runner(python=python)._extra_env("/tmp/s")


# --- limits ----------------------------------------------------------------


def test_limits_never_raise_a_ceiling_the_host_has_already_set():
    """If the host is stricter than we are, the host wins.

    Run in a forked child: apply() changes the calling process, and lowering
    this one's descriptor ceiling breaks every test that runs after it — which
    is exactly what happened the first time this was written in-process.
    """
    import resource

    read_fd, write_fd = os.pipe()
    pid = os.fork()
    if pid == 0:
        try:
            from arena_sandbox.limits import apply

            apply(Limits(open_files=10**9))
            soft, hard = resource.getrlimit(resource.RLIMIT_NOFILE)
            ok = hard == resource.RLIM_INFINITY or soft <= hard
            os.write(write_fd, b"1" if ok else b"0")
        except Exception:
            os.write(write_fd, b"0")
        finally:
            os._exit(0)

    os.close(write_fd)
    verdict = os.read(read_fd, 1)
    os.close(read_fd)
    os.waitpid(pid, 0)
    assert verdict == b"1"


def test_import_roots_and_readable_roots_agree(python):
    # They were two lists once, and the guard refused to read a package that
    # PYTHONPATH had just told the child to import.
    runner = Runner(python=python)
    readable = set(runner._readable_roots())
    for root in runner._import_roots():
        assert root in readable


def test_system_roots_cover_this_platform_without_opening_etc():
    roots = system_roots()
    assert roots
    # /etc holds secrets; only named files from it are ever allowed.
    assert "/etc" not in roots
    assert not any(r == "/home" or r == "/Users" for r in roots)


# --- the pool's own supervision -------------------------------------------


def test_the_pool_restarts_a_server_that_has_died(python, bundle):
    pool = ForkPool(python=python, wall_clock_seconds=10.0)
    try:
        assert pool.run(GOOD_AGENT, bundle).ok
        # Kill the fork server out from under it, the way an OOM killer would.
        server = pool._server
        assert server is not None
        os.kill(server.pid, 9)
        server.wait(timeout=5)

        out = pool.run(GOOD_AGENT, bundle)
        assert out.ok, f"the pool did not recover: {out.error}"
    finally:
        pool.close()


def test_closing_the_pool_twice_is_harmless(python):
    pool = ForkPool(python=python)
    pool.close()
    pool.close()


def test_a_pool_that_cannot_start_reports_it(bundle):
    pool = ForkPool(python="/nonexistent/python")
    out = pool.run(GOOD_AGENT, bundle)
    assert not out.ok
    assert out.error_kind == "sandbox_error"
