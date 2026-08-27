"""Resource ceilings applied to the child before it runs anything.

These are set with setrlimit in the child's pre-exec step, so they are in force
before the first line of agent code is compiled. Unlike the audit hook, they are
enforced by the kernel: no amount of native code gets around them.

They overlap deliberately with the container's own limits (--memory, --pids-limit,
--cpus). Either alone would do; both means a mistake in one is not the whole
story.
"""

from __future__ import annotations

import resource
from dataclasses import dataclass


@dataclass(frozen=True)
class Limits:
    """What one decision is allowed to consume."""

    # Address space. LangGraph and pydantic are not small, so this is generous
    # by the standards of a strategy and tight by the standards of a machine.
    memory_bytes: int = 768 * 1024 * 1024
    # CPU seconds. A hard backstop under the wall clock: a tight loop burns this
    # and takes SIGXCPU, which the parent reports as the agent's fault. The wall
    # clock still governs, because a sleeping agent burns no CPU at all.
    cpu_seconds: int = 20
    # Processes. The single most effective defence against a fork bomb, and the
    # reason one does not need to be caught by anything cleverer.
    processes: int = 24
    # Anything the agent writes. It has a scratch directory and no reason to
    # fill a disk.
    file_bytes: int = 8 * 1024 * 1024
    # Open files. Bounded so a leak cannot exhaust the host's descriptors.
    open_files: int = 128
    # Core dumps are never wanted and can be large.
    core_bytes: int = 0


def apply(limits: Limits) -> None:
    """Set every limit. Runs in the child, between fork and exec.

    Failures are ignored per limit rather than raised. Not every limit exists on
    every platform — macOS has no usable RLIMIT_NPROC per process, for one — and
    a development machine that cannot set one of them should still run the other
    five rather than refuse to start. Production is Linux in a container, where
    they all apply, and where the container sets its own besides.
    """
    for name, value in (
        ("RLIMIT_AS", limits.memory_bytes),
        ("RLIMIT_DATA", limits.memory_bytes),
        ("RLIMIT_CPU", limits.cpu_seconds),
        ("RLIMIT_NPROC", limits.processes),
        ("RLIMIT_FSIZE", limits.file_bytes),
        ("RLIMIT_NOFILE", limits.open_files),
        ("RLIMIT_CORE", limits.core_bytes),
    ):
        which = getattr(resource, name, None)
        if which is None:
            continue
        try:
            soft, hard = resource.getrlimit(which)
            # Never raise a ceiling: if the host is already stricter, that wins.
            ceiling = value if hard in (resource.RLIM_INFINITY, -1) else min(value, hard)
            resource.setrlimit(which, (ceiling, ceiling))
        except (ValueError, OSError):
            continue


# Environment variables the child is allowed to see.
#
# An allowlist rather than a denylist. The threat is not a variable we thought
# of and forgot to remove; it is the one the deployment adds next year. The
# child needs to find Python and its own packages and nothing else — in
# particular no ANTHROPIC_API_KEY, no cloud metadata token, no database URL.
_KEEP = ("PATH", "PYTHONPATH", "PYTHONHOME", "LANG", "LC_ALL", "TZ")


def clean_environment(base: dict[str, str], extra: dict[str, str] | None = None) -> dict[str, str]:
    """The environment the child gets: six variables, plus what we choose to add."""
    env = {key: base[key] for key in _KEEP if key in base}
    # Unbuffered, so the result line is not lost if the child is killed, and no
    # .pyc writes into a read-only filesystem.
    env["PYTHONUNBUFFERED"] = "1"
    env["PYTHONDONTWRITEBYTECODE"] = "1"
    # A hash seed the agent cannot predict, so dictionary ordering cannot be
    # used to smuggle state between decisions.
    env["PYTHONHASHSEED"] = "random"
    if extra:
        env.update(extra)
    return env
