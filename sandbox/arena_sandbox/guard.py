"""What stops untrusted code from the inside.

This is the *inner* layer. The outer one is the container: no network
namespace, a read-only root filesystem, a non-root user, dropped capabilities,
a pid ceiling and a seccomp profile. That is the boundary we actually rely on,
and it is described in sandbox/README.md.

This layer exists because the outer one is a single point of failure, and
because a misconfigured container is indistinguishable from a working one until
someone tests it. An audit hook is cheap, and it turns "the container held" into
"both layers held".

Be clear about what an audit hook is worth on its own: it is enforced by the
interpreter, so it stops ordinary Python — `socket.socket()`, `open("/etc/passwd")`,
`subprocess.run(...)`. Native code called through a library we did not block
could still reach a syscall directly. That is precisely what seccomp and the
empty network namespace are for. Neither layer is sufficient; together they are
good.

A hook cannot be removed once installed (CPython offers no API to do so), and
this one is installed before any agent code is imported.
"""

from __future__ import annotations

import sys
from pathlib import Path

__all__ = ["SandboxViolation", "install", "system_roots"]


class SandboxViolation(Exception):
    """Raised inside the child when agent code attempts something forbidden.

    It inherits from Exception rather than BaseException deliberately: agent
    code is allowed to catch it. Whether the agent notices or not, the attempt
    has already been refused, and a broad `except Exception` in someone's
    strategy should not be the difference between a refusal and a crash.
    """


# Events that are never allowed, with the message the author will see.
#
# Written as a table because the list is the security policy: it should be
# readable in one screen, and adding to it should not mean reading code.
_FORBIDDEN = {
    # Network. The container has no network namespace; this catches the attempt
    # earlier and names it.
    "socket.__new__": "opening a socket",
    "socket.connect": "connecting to a host",
    "socket.bind": "listening on a port",
    "socket.getaddrinfo": "resolving a hostname",
    # Subprocesses. RLIMIT_NPROC and --pids-limit bound the damage; this
    # refuses outright.
    "os.system": "running a shell command",
    "os.exec": "replacing the process",
    "os.spawn": "spawning a process",
    "os.posix_spawn": "spawning a process",
    "os.fork": "forking",
    "os.forkpty": "forking",
    "subprocess.Popen": "starting a subprocess",
    "pty.spawn": "spawning a terminal",
    # Native code, which is how an audit hook gets bypassed. Blocking dlopen
    # closes the obvious route; seccomp covers the rest.
    "ctypes.dlopen": "loading a native library",
    "ctypes.dlsym": "resolving a native symbol",
    "ctypes.call_function": "calling a native function",
    "ctypes.addressof": "taking a raw address",
    # Reaching into the interpreter's own memory.
    "sys._getframe": None,  # too common to block; see _ALLOWED_NOISE
}

# Blocking these would break ordinary Python, so they are recorded as allowed
# rather than silently missing from the table above.
_ALLOWED_NOISE = {"sys._getframe", "sys._current_frames"}


# Read-only operating-system files that any Python process legitimately reads.
#
# Importing a C extension, working out the local timezone, or asking what OS
# this is all touch these. They are on the readable list because refusing them
# breaks `import pydantic`, and they are safe to allow because none of them hold
# user data — which is the whole point of the policy. /etc, home directories,
# /var and /proc stay unreadable, and that is where anything worth stealing is.
_SYSTEM_ROOTS = {
    "darwin": (
        "/System/Library",
        "/usr/lib",
        "/usr/share",
        "/Library/Frameworks",
        "/private/var/db/timezone",
    ),
    "linux": (
        "/lib",
        "/lib64",
        "/usr/lib",
        "/usr/lib64",
        "/usr/share",
        "/usr/local/lib",
    ),
}

# Individual files rather than directories, because their parent holds
# secrets. /etc/passwd must stay refused; /etc/localtime must not.
_SYSTEM_FILES = ("/etc/localtime", "/etc/ld.so.cache", "/etc/ssl/certs")


def system_roots() -> list[str]:
    """OS paths a normal import needs, for the platform we are actually on."""
    key = "darwin" if sys.platform == "darwin" else "linux"
    return [*_SYSTEM_ROOTS.get(key, ()), *_SYSTEM_FILES]


class _Policy:
    """Holds the roots that may be read, so `install` can be called once."""

    def __init__(self, readable: tuple[str, ...], writable: tuple[str, ...]) -> None:
        self.readable = readable
        self.writable = writable
        self.armed = False


_policy = _Policy((), ())


def _under(path: str, roots: tuple[str, ...]) -> bool:
    if not roots:
        return False
    try:
        resolved = str(Path(path).resolve())
    except (OSError, ValueError):
        return False
    return any(resolved == root or resolved.startswith(root + "/") for root in roots)


def _check_open(args: tuple) -> None:
    """Filesystem policy: read the interpreter and our own packages, nothing else.

    Agent code legitimately reads files — every `import` does. What it has no
    business reading is /etc/passwd, an SSH key, or another tenant's job
    directory, so reads are confined to the Python installation and the
    packages we ship, and writes to the job's own scratch directory.
    """
    if not args:
        return
    path = args[0]
    if not isinstance(path, str):
        # A file descriptor rather than a path. The descriptor had to come from
        # somewhere, and that somewhere was already checked.
        return

    mode = args[1] if len(args) > 1 and isinstance(args[1], str) else "r"
    writing = any(c in mode for c in "wax+")

    if writing:
        if not _under(path, _policy.writable):
            raise SandboxViolation(f"writing to {path} is not allowed in the sandbox")
        return

    if not _under(path, _policy.readable) and not _under(path, _policy.writable):
        raise SandboxViolation(f"reading {path} is not allowed in the sandbox")


def _hook(event: str, args: tuple) -> None:
    if not _policy.armed:
        return
    if event in _ALLOWED_NOISE:
        return

    reason = _FORBIDDEN.get(event)
    if reason is not None:
        raise SandboxViolation(f"{reason} is not allowed in the sandbox")

    if event == "open":
        _check_open(args)


def install(readable: list[str], writable: list[str]) -> None:
    """Arm the policy. Call once, before importing anything untrusted.

    Installing the hook and arming it are separate steps: the hook has to be
    registered before agent code exists, but it must not police the runner's own
    start-up, which legitimately reads and writes wherever it was configured to.
    """
    _policy.readable = tuple(sorted({str(Path(p).resolve()) for p in readable if p}))
    _policy.writable = tuple(sorted({str(Path(p).resolve()) for p in writable if p}))
    sys.addaudithook(_hook)
    _policy.armed = True
