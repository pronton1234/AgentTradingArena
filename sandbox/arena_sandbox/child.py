"""Runs exactly one decision, then exits.

One process per decision, never reused. A pool would be faster and would also
mean one agent's leaked global state, monkeypatched module or half-finished
thread is another agent's starting condition — for a competitive ladder that is
not a performance trade, it is a correctness one.

Invoked as `python -m arena_sandbox.child`. The job arrives on stdin and the
result leaves on stdout, both as one line of JSON, so the parent needs no shared
filesystem and no port.

Everything this process prints to stdout other than that line would corrupt the
result, so stdout is redirected for the duration of the agent's own code and
whatever it wrote is returned as `stdout` for the author to read.
"""

from __future__ import annotations

import io
import json
import os
import sys
import traceback
from contextlib import redirect_stderr, redirect_stdout

# The real stdout, captured before anything can redirect it.
_RESULT_STREAM = sys.stdout

# How much of the agent's own printing to keep. Enough to debug with, bounded so
# a print inside a loop cannot fill the pipe and hang the parent.
MAX_CAPTURED_OUTPUT = 16 * 1024


def _fail(kind: str, message: str, output: str = "") -> dict:
    return {
        "ok": False,
        "error_kind": kind,
        "error": message,
        "decision": None,
        "stdout": output[-MAX_CAPTURED_OUTPUT:],
    }


def run(job: dict) -> dict:
    """Compile the agent, build its graph, and make one decision."""
    code = job.get("code") or ""
    request = job.get("request") or {}

    if not code.strip():
        return _fail("empty", "there is no code to run")

    captured = io.StringIO()
    try:
        from arena_agents.contract import DecisionRequest

        parsed = DecisionRequest.model_validate(request)
    except Exception as exc:
        return _fail("bad_request", f"the decision request did not parse: {exc}")

    namespace: dict = {"__name__": "agent"}
    try:
        with redirect_stdout(captured), redirect_stderr(captured):
            compiled = compile(code, "agent.py", "exec")
            exec(compiled, namespace)

            build = namespace.get("build")
            if not callable(build):
                return _fail(
                    "no_build",
                    "the module must define build() returning a compiled graph",
                    captured.getvalue(),
                )

            graph = build()
            state = graph.invoke({"request": parsed, "actions": []})
    except SystemExit as exc:
        # An agent calling sys.exit() is a failed decision, not a clean run.
        return _fail("exited", f"the agent exited early (status {exc.code})", captured.getvalue())
    except BaseException as exc:
        # BaseException so that a KeyboardInterrupt or a MemoryError from the
        # agent is reported as that agent's failure rather than escaping and
        # being read by the parent as a crashed sandbox.
        return _fail(
            type(exc).__name__,
            "".join(traceback.format_exception_only(type(exc), exc)).strip(),
            captured.getvalue(),
        )

    decision = _decision_from(state)
    if decision is None:
        return _fail(
            "bad_decision",
            "the graph finished without producing any actions",
            captured.getvalue(),
        )
    return {
        "ok": True,
        "error_kind": "",
        "error": "",
        "decision": decision,
        "stdout": captured.getvalue()[-MAX_CAPTURED_OUTPUT:],
    }


def _decision_from(state) -> dict | None:
    """Shape the graph's final state into the wire contract.

    Validated here rather than trusted: this is the one place where data
    crosses from untrusted code back to the platform, and the platform should
    never be the first thing to discover that `actions` was a string.
    """
    if not isinstance(state, dict):
        return None
    actions = state.get("actions")
    if not isinstance(actions, list):
        return None

    try:
        from arena_agents.contract import DecisionResponse

        response = DecisionResponse.model_validate({
            "actions": actions,
            "reasoning": {
                "thesis": str(state.get("thesis") or "")[:2000],
                "explanation": str(state.get("explanation") or "")[:4000],
                "confidence": _as_float(state.get("confidence")),
                "signals": state.get("signals") if isinstance(state.get("signals"), dict) else {},
                "decided_by": "sandbox",
            },
        })
    except Exception:
        return None
    return response.model_dump(mode="json")


def _as_float(value) -> float:
    try:
        result = float(value)
    except (TypeError, ValueError):
        return 0.0
    # NaN and infinity are not JSON, and an agent that returns one should not
    # take the platform's encoder down with it.
    if result != result or result in (float("inf"), float("-inf")):
        return 0.0
    return max(0.0, min(1.0, result))


def main() -> int:
    raw = sys.stdin.read()
    try:
        job = json.loads(raw)
    except Exception as exc:
        result = _fail("bad_job", f"the job did not parse: {exc}")
    else:
        # Arm the guard before any of the agent's code is compiled, and after
        # the job has been read — reading stdin is the runner's business, not
        # something the policy should have an opinion about.
        from .guard import install

        preload_error = _preload()
        install(
            readable=job.get("readable_roots") or _default_readable(),
            writable=job.get("writable_roots") or [],
        )
        if preload_error:
            result = _fail("sandbox_error", preload_error)
            _RESULT_STREAM.write(json.dumps(result))
            _RESULT_STREAM.flush()
            return 0
        try:
            result = run(job)
        except BaseException as exc:  # the guard fires as an exception
            result = _fail(type(exc).__name__, str(exc))

    _RESULT_STREAM.write(json.dumps(result))
    _RESULT_STREAM.flush()
    return 0


def _preload() -> str:
    """Import everything trusted, before the guard is armed.

    C extensions are loaded with dlopen, and the guard refuses dlopen — that is
    how an audit hook is bypassed, so it has to. Doing it in this order means
    pydantic and langgraph finish loading their native parts while they are
    still allowed to, and agent code inherits them from sys.modules without
    needing to load anything native of its own.

    The consequence is deliberate: an agent can still `import math` or
    `statistics`, because those are pure Python and only need a file read, but
    it cannot pull in a new compiled package. The SDK is the surface agents are
    meant to write against, and it is fully loaded by the time they run.

    Returns an empty string on success, or a message explaining what failed.
    """
    try:
        import arena_agents.contract  # noqa: F401
        import arena_agents.sdk  # noqa: F401

        return ""
    except Exception as exc:  # pragma: no cover - a broken image, not a broken agent
        return f"the sandbox image is incomplete: {type(exc).__name__}: {exc}"


def _default_readable() -> list[str]:
    """Where a legitimate import may come from."""
    from .guard import system_roots

    roots = [sys.prefix, sys.base_prefix, *system_roots()]
    roots.extend(p for p in sys.path if p)
    return roots


if __name__ == "__main__":
    raise SystemExit(main())
