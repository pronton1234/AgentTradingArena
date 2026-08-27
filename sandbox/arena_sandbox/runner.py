"""Spawns one child per decision and makes sure it dies.

The important word is *makes sure*. A timeout that calls terminate() on the
child and returns is not a timeout: agent code that forked before the limit was
reached leaves the children behind, and on a machine running one decision every
few seconds those accumulate until nothing else can start.

So the child is put in its own process group and the whole group is signalled —
SIGTERM, then SIGKILL if it is still there. Nothing survives its decision.
"""

from __future__ import annotations

import json
import os
import shutil
import signal
import subprocess
import sys
import tempfile
import time
from dataclasses import dataclass, field
from pathlib import Path

from .limits import Limits, apply, clean_environment

# How long to wait after SIGTERM before SIGKILL. Long enough for a well-behaved
# process to finish writing its result, short enough not to matter.
GRACE_SECONDS = 1.5

# A ceiling on what the child may return, in case it decides to print a novel.
MAX_RESULT_BYTES = 4 * 1024 * 1024


@dataclass
class Outcome:
    """What happened when we ran one decision."""

    ok: bool
    decision: dict | None = None
    error: str = ""
    error_kind: str = ""
    stdout: str = ""
    duration_ms: float = 0.0
    # True when the wall clock, not the agent, ended the run.
    timed_out: bool = False
    extra: dict = field(default_factory=dict)


class Runner:
    """Runs untrusted agent code in a child process with hard limits."""

    def __init__(
        self,
        python: str | None = None,
        limits: Limits | None = None,
        wall_clock_seconds: float = 15.0,
        broker_url: str = "",
        package_root: str | None = None,
    ) -> None:
        # Absolute, because the child runs with cwd set to its scratch
        # directory and a relative interpreter path would not resolve there.
        self.python = str(Path(python).resolve()) if python else sys.executable
        self.limits = limits or Limits()
        self.wall_clock_seconds = wall_clock_seconds
        self.broker_url = broker_url
        # Where arena_agents and arena_sandbox live, so the child can import
        # them. Anything outside this and the interpreter is unreadable.
        self.package_root = package_root or str(Path(__file__).resolve().parents[1])

    def run(self, code: str, request: dict, agent_id: int = 0) -> Outcome:
        """Run one decision. Never raises.

        The caller is the arena. A sandbox that throws is a sandbox that can
        stop a session, which is the one thing this whole component exists to
        prevent — so every failure, including a failure of this code, comes back
        as an Outcome the platform can turn into a hold.
        """
        started = time.monotonic()
        scratch = ""
        try:
            scratch = tempfile.mkdtemp(prefix="arena-decision-")
            return self._run_in(scratch, code, request, started, agent_id)
        except BaseException as exc:
            return Outcome(
                ok=False,
                error=f"the sandbox failed to run the agent: {type(exc).__name__}: {exc}",
                error_kind="sandbox_error",
                duration_ms=(time.monotonic() - started) * 1000,
            )
        finally:
            if scratch:
                shutil.rmtree(scratch, ignore_errors=True)

    def _run_in(self, scratch: str, code: str, request: dict, started: float,
                agent_id: int = 0) -> Outcome:
        job = json.dumps({
            "code": code,
            "request": request,
            "agent_id": int(agent_id or 0),
            "readable_roots": self._readable_roots(),
            "writable_roots": [scratch],
        })

        env = clean_environment(os.environ, self._extra_env(scratch))
        limits = self.limits

        popen_kwargs: dict = {
            "stdin": subprocess.PIPE,
            "stdout": subprocess.PIPE,
            "stderr": subprocess.PIPE,
            "env": env,
            "cwd": scratch,
            # Text pipes with a replacing decoder: agent output is arbitrary
            # bytes, and a stray 0x80 in a print() must not become a decode
            # error that loses an otherwise valid decision.
            "text": True,
            "encoding": "utf-8",
            "errors": "replace",
        }
        if os.name == "posix":
            # start_new_session gives the child its own process group, which is
            # what makes killing the whole tree possible. preexec_fn runs
            # between fork and exec, so the limits are in force before the
            # interpreter has read a line of agent code.
            popen_kwargs["start_new_session"] = True
            popen_kwargs["preexec_fn"] = lambda: apply(limits)

        try:
            # -P so the scratch directory is not on sys.path, -s so no user
            # site-packages, -B so nothing is written next to the source.
            #
            # Not -I, which would be the obvious choice: it implies -E, and -E
            # discards PYTHONPATH — the one variable the child needs to find its
            # own package. -E guards against a hostile environment, and this
            # environment is built by clean_environment() from an allowlist, so
            # there is nothing there to guard against.
            child = subprocess.Popen(
                [self.python, "-P", "-s", "-B", "-m", "arena_sandbox.child"], **popen_kwargs
            )
        except OSError as exc:
            return Outcome(
                ok=False,
                error=f"could not start the sandbox: {exc}",
                error_kind="spawn_failed",
                duration_ms=(time.monotonic() - started) * 1000,
            )

        timed_out = False
        try:
            stdout, stderr = child.communicate(job, timeout=self.wall_clock_seconds)
        except subprocess.TimeoutExpired:
            timed_out = True
            self._kill_group(child)
            stdout, stderr = self._drain(child)
        finally:
            # Even on the happy path: the agent may have left children behind,
            # and this is the only moment we still know the group id.
            self._kill_group(child, only_survivors=True)

        duration = (time.monotonic() - started) * 1000

        if timed_out:
            return Outcome(
                ok=False,
                error=f"the agent did not finish within {self.wall_clock_seconds:g}s",
                error_kind="timeout",
                timed_out=True,
                stdout=(stdout or "")[-16384:],
                duration_ms=duration,
            )

        return self._interpret(child, stdout, stderr, duration)

    def _interpret(self, child, stdout: str | None, stderr: str | None, duration: float) -> Outcome:
        raw = (stdout or "").strip()
        if len(raw) > MAX_RESULT_BYTES:
            return Outcome(
                ok=False,
                error="the sandbox returned more than it is allowed to",
                error_kind="oversized",
                duration_ms=duration,
            )

        if not raw:
            # No result line. The child was killed by a signal — out of memory,
            # over its CPU limit, or it managed to crash the interpreter. Say
            # which, because "no output" is not something an author can act on.
            return Outcome(
                ok=False,
                error=self._describe_death(child.returncode, stderr),
                error_kind="killed",
                duration_ms=duration,
            )

        try:
            parsed = json.loads(raw)
        except json.JSONDecodeError:
            return Outcome(
                ok=False,
                error="the sandbox returned something that was not a result",
                error_kind="unparseable",
                stdout=raw[-16384:],
                duration_ms=duration,
            )

        return Outcome(
            ok=bool(parsed.get("ok")),
            decision=parsed.get("decision"),
            error=str(parsed.get("error") or ""),
            error_kind=str(parsed.get("error_kind") or ""),
            stdout=str(parsed.get("stdout") or ""),
            duration_ms=duration,
        )

    @staticmethod
    def _describe_death(returncode: int | None, stderr: str | None) -> str:
        detail = (stderr or "").strip()[-600:]
        if returncode is not None and returncode < 0:
            signame = signal.Signals(-returncode).name
            reasons = {
                "SIGKILL": "it was killed — most likely it ran out of memory",
                "SIGXCPU": "it used more CPU time than a decision is allowed",
                "SIGSEGV": "it crashed the interpreter",
                "SIGABRT": "it aborted",
            }
            why = reasons.get(signame, f"it was killed by {signame}")
            return f"the agent produced no decision: {why}"
        if detail:
            return f"the agent produced no decision: {detail}"
        return "the agent produced no decision"

    @staticmethod
    def _drain(child) -> tuple[str, str]:
        try:
            return child.communicate(timeout=GRACE_SECONDS)
        except Exception:
            return "", ""

    @staticmethod
    def _kill_group(child, only_survivors: bool = False) -> None:
        """Signal the child's whole process group, not just the child.

        Anything the agent spawned shares that group. Killing only the child
        leaves orphans that keep running, holding memory, on a host that will be
        asked to run another decision in a moment.
        """
        if os.name != "posix":
            if child.poll() is None:
                child.kill()
            return
        try:
            group = os.getpgid(child.pid)
        except (ProcessLookupError, PermissionError, OSError):
            return

        if only_survivors and child.poll() is not None:
            # The child is done; sweep anything it left behind. If the group is
            # already empty this raises and there is nothing to do.
            try:
                os.killpg(group, signal.SIGKILL)
            except (ProcessLookupError, PermissionError, OSError):
                pass
            return

        for sig in (signal.SIGTERM, signal.SIGKILL):
            try:
                os.killpg(group, sig)
            except (ProcessLookupError, PermissionError, OSError):
                return
            deadline = time.monotonic() + GRACE_SECONDS
            while time.monotonic() < deadline:
                if child.poll() is not None:
                    break
                time.sleep(0.05)
            if child.poll() is not None:
                # The leader is gone; make sure the rest of the group is too.
                try:
                    os.killpg(group, signal.SIGKILL)
                except (ProcessLookupError, PermissionError, OSError):
                    pass
                return

    def _import_roots(self) -> list[str]:
        """The directories the child may import from.

        One list, used for both PYTHONPATH and the guard's readable set. They
        were separate lists once, and the guard duly refused to read a package
        that PYTHONPATH had just told the child to import — a failure that looks
        like a broken agent and is not.
        """
        return [self.package_root, self._agents_root()]

    def _readable_roots(self) -> list[str]:
        from .guard import system_roots

        roots = [sys.prefix, sys.base_prefix, *system_roots()]
        roots.extend(self._import_roots())
        roots.extend(p for p in sys.path if p and p != ".")
        return roots

    def _extra_env(self, scratch: str) -> dict[str, str]:
        extra = {
            "PYTHONPATH": os.pathsep.join(self._import_roots()),
            "TMPDIR": scratch,
            "HOME": scratch,
        }
        if self.broker_url:
            # The one address the agent's world contains. Inside the container
            # this is a unix socket proxied by the runner, so even this is not a
            # route to the network.
            extra["ARENA_MODEL_BROKER_URL"] = self.broker_url
        return extra

    def _agents_root(self) -> str:
        """Where arena_agents lives, so the SDK can be imported."""
        return str(Path(self.package_root).parent / "agents")
