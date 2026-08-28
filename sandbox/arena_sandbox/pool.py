"""Supervises the fork server.

Two levels of supervision, because there are two things that can hang. The fork
server watches each decision and kills it if it overruns; this watches the fork
server and replaces it if it stops answering. Without the second level, one
wedged server means every subsequent decision on that host fails, and the
failure looks like every agent being broken at once.

The server is started lazily and restarted on any protocol trouble, so a
platform that never runs a sandboxed agent never pays for one.
"""

from __future__ import annotations

import json
import os
import subprocess
import sys
import threading
import time
from dataclasses import asdict
from pathlib import Path

from .limits import Limits, clean_environment
from .runner import Outcome, Runner

HEADER_BYTES = 10

# Variables the fork server needs and the agent must never see. They are passed
# through to the server explicitly and removed in the child after the fork.
SUPERVISOR_ONLY = (
    "ARENA_PLATFORM_BROKER_URL",
    "ARENA_PLATFORM_HISTORY_URL",
    "ARENA_SANDBOX_TOKEN",
)

# How much longer than the decision's own budget to wait for the server that is
# supervising it. If the server has not answered by then it is not going to.
SUPERVISOR_MARGIN_SECONDS = 8.0


class ForkPool:
    """Runs decisions through a warm, forking child process.

    Not thread-safe by design of the protocol — one request and one response on
    a pipe — so access is serialised with a lock. A host that needs more
    concurrency runs more pools, which is also how it bounds how many decisions
    can be in flight at once.
    """

    def __init__(
        self,
        python: str | None = None,
        limits: Limits | None = None,
        wall_clock_seconds: float = 15.0,
        broker_url: str = "",
        package_root: str | None = None,
    ) -> None:
        # Reuse the Runner for everything about *how* a decision is set up —
        # the environment, the roots, the interpreter — so the warm path and
        # the cold path cannot drift apart in what they allow.
        self._config = Runner(
            python=python,
            limits=limits,
            wall_clock_seconds=wall_clock_seconds,
            broker_url=broker_url,
            package_root=package_root,
        )
        self._lock = threading.Lock()
        self._server: subprocess.Popen | None = None
        self._scratch: str | None = None

    # --- lifecycle ---------------------------------------------------------

    def start(self) -> None:
        with self._lock:
            self._ensure_started()

    def close(self) -> None:
        with self._lock:
            self._stop()

    def _ensure_started(self) -> None:
        if self._server is not None and self._server.poll() is None:
            return
        self._stop()

        import tempfile

        self._scratch = tempfile.mkdtemp(prefix="arena-zygote-")
        # The fork server, and only the fork server, is told how to reach the
        # platform. clean_environment is an allowlist, so these have to be
        # named; the forked child scrubs them again before running anyone's
        # code, which is what keeps the secret out of the agent's process.
        supervisor = dict(self._config._extra_env(self._scratch))
        for name in SUPERVISOR_ONLY:
            value = os.environ.get(name, "")
            if value:
                supervisor[name] = value
        env = clean_environment(os.environ, supervisor)

        self._server = subprocess.Popen(
            [self._config.python, "-P", "-s", "-B", "-m", "arena_sandbox.zygote"],
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.DEVNULL,
            env=env,
            cwd=self._scratch,
            start_new_session=os.name == "posix",
        )

        hello = self._receive(timeout=60.0)
        if not hello or not hello.get("ready"):
            detail = (hello or {}).get("error") or "the fork server did not start"
            self._stop()
            raise RuntimeError(detail)

    def _stop(self) -> None:
        server, self._server = self._server, None
        if server is not None:
            try:
                if server.stdin:
                    server.stdin.close()
            except OSError:
                pass
            self._kill_tree(server)
        scratch, self._scratch = self._scratch, None
        if scratch:
            import shutil

            shutil.rmtree(scratch, ignore_errors=True)

    @staticmethod
    def _kill_tree(server: subprocess.Popen) -> None:
        """Kill the server's whole session, not just the server.

        It may have a decision mid-fork. Signalling only the leader would leave
        that decision running with nothing supervising it.
        """
        import signal

        if os.name != "posix":
            server.kill()
            return
        try:
            os.killpg(os.getpgid(server.pid), signal.SIGKILL)
        except (ProcessLookupError, PermissionError, OSError):
            try:
                server.kill()
            except OSError:
                pass
        try:
            server.wait(timeout=2)
        except subprocess.TimeoutExpired:
            pass

    # --- running -----------------------------------------------------------

    def run(self, code: str, request: dict, agent_id: int = 0) -> Outcome:
        """Run one decision. Never raises, for the same reason Runner.run does not.

        `agent_id` identifies whose model key an ask_model() call should spend.
        It is passed alongside the code rather than read out of the request, so
        that code which rewrites its own request cannot name somebody else.
        """
        started = time.monotonic()
        with self._lock:
            try:
                return self._run_locked(code, request, started, agent_id)
            except BaseException as exc:
                # Whatever went wrong, the server is no longer trustworthy.
                self._stop()
                return Outcome(
                    ok=False,
                    error=f"the sandbox failed to run the agent: {type(exc).__name__}: {exc}",
                    error_kind="sandbox_error",
                    duration_ms=(time.monotonic() - started) * 1000,
                )

    def _run_locked(self, code: str, request: dict, started: float, agent_id: int = 0) -> Outcome:
        self._ensure_started()
        scratch = self._decision_scratch()
        try:
            job = {
                "code": code,
                "request": request,
                "agent_id": int(agent_id or 0),
                "wall_clock": self._config.wall_clock_seconds,
                "limits": asdict(self._config.limits),
                "readable_roots": self._config._readable_roots() + [scratch],
                "writable_roots": [scratch],
            }
            self._send(job)
            reply = self._receive(
                timeout=self._config.wall_clock_seconds + SUPERVISOR_MARGIN_SECONDS
            )
        finally:
            import shutil

            shutil.rmtree(scratch, ignore_errors=True)

        if reply is None:
            # The server stopped answering. Replace it, so the next decision is
            # not also lost, and report this one as the sandbox's failure rather
            # than the agent's.
            self._stop()
            return Outcome(
                ok=False,
                error="the sandbox stopped responding and has been restarted",
                error_kind="sandbox_error",
                duration_ms=(time.monotonic() - started) * 1000,
            )

        return Outcome(
            ok=bool(reply.get("ok")),
            decision=reply.get("decision"),
            error=str(reply.get("error") or ""),
            error_kind=str(reply.get("error_kind") or ""),
            stdout=str(reply.get("stdout") or ""),
            timed_out=bool(reply.get("timed_out")),
            duration_ms=float(reply.get("duration_ms") or (time.monotonic() - started) * 1000),
        )

    def _decision_scratch(self) -> str:
        import tempfile

        return tempfile.mkdtemp(prefix="arena-decision-", dir=self._scratch or None)

    # --- protocol ----------------------------------------------------------

    def _send(self, payload: dict) -> None:
        server = self._server
        if server is None or server.stdin is None:
            raise RuntimeError("the fork server is not running")
        body = json.dumps(payload).encode()
        server.stdin.write(f"{len(body):0{HEADER_BYTES}d}".encode())
        server.stdin.write(body)
        server.stdin.flush()

    def _receive(self, timeout: float) -> dict | None:
        """Read one length-prefixed message, giving up after `timeout`.

        Reads on a background thread rather than with select, because the
        server's stdout is a buffered pipe object and mixing the two is how
        partial reads get lost.
        """
        server = self._server
        if server is None or server.stdout is None:
            return None

        box: list = []

        def read() -> None:
            try:
                header = server.stdout.read(HEADER_BYTES)
                if not header or len(header) < HEADER_BYTES:
                    return
                length = int(header)
                body = server.stdout.read(length)
                if len(body) < length:
                    return
                box.append(json.loads(body))
            except (ValueError, OSError, json.JSONDecodeError):
                return

        thread = threading.Thread(target=read, daemon=True)
        thread.start()
        thread.join(timeout)
        if thread.is_alive():
            return None
        return box[0] if box else None
