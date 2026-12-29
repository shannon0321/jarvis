#!/usr/bin/env python3
"""Run one release gate at a time on a machine.

    python3 scripts/test/gate_lock.py [--no-wait] -- COMMAND ...

Two gates side by side roughly doubled each other's run time and made timing-sensitive tests fail. The lock is an
flock on a per-user file in /tmp, which every checkout and worktree shares; it is held while COMMAND runs, and the
kernel releases it however this process ends. A second gate waits and says who holds the lock; with --no-wait it exits
75 at once. A COMMAND that starts a gate itself is already inside the lock and is not locked again.
PERSONA_TEST_GATE_LOCK names another lock file.
"""
import argparse
import fcntl
import os
import signal
import subprocess
import sys
import time

HELD = "PERSONA_TEST_GATE_HELD"  # set for COMMAND: the lock file its parent holds
BUSY = 75  # as scripts/deploy/operation_lock.py: the lock is taken


def lock_path(environ):
    return environ.get("PERSONA_TEST_GATE_LOCK") or "/tmp/persona-test-gate-%d.lock" % os.getuid()


def acquire(path, wait, say):
    """(descriptor, "") once the lock on path is held, else (None, holder) when it is taken and wait is off."""
    descriptor = os.open(path, os.O_RDWR | os.O_CREAT | os.O_NOFOLLOW, 0o600)
    try:
        fcntl.flock(descriptor, fcntl.LOCK_EX | fcntl.LOCK_NB)
    except BlockingIOError:
        holder = os.pread(descriptor, 500, 0).decode("utf-8", "replace").strip() or "an unknown process"
        if not wait:
            os.close(descriptor)
            return None, holder
        say("test gate: waiting for %s" % holder)
        fcntl.flock(descriptor, fcntl.LOCK_EX)
    owner = "pid %d in %s since %s\n" % (os.getpid(), os.getcwd(), time.strftime("%Y-%m-%d %H:%M:%S"))
    os.ftruncate(descriptor, 0)
    os.pwrite(descriptor, owner.encode("utf-8"), 0)
    return descriptor, ""


def run(command, environ):
    """COMMAND in its own process group, ended with this process's signals; its exit status, 128+N when signalled."""
    child = subprocess.Popen(command, env=environ, start_new_session=True)

    def forward(signum, _frame):
        try:
            os.killpg(child.pid, signum)
        except (OSError, ProcessLookupError):
            pass

    previous = {name: signal.signal(name, forward) for name in (signal.SIGINT, signal.SIGTERM, signal.SIGHUP)}
    try:
        status = child.wait()
    finally:
        for name, handler in previous.items():
            signal.signal(name, handler)
    return status if status >= 0 else 128 - status


def main(argv=None, environ=None):
    argv = sys.argv[1:] if argv is None else argv
    environ = dict(os.environ if environ is None else environ)
    parser = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    parser.add_argument("--no-wait", action="store_true", help="exit %d instead of waiting for the lock" % BUSY)
    parser.add_argument("command", nargs=argparse.REMAINDER)
    args = parser.parse_args(argv)
    command = args.command[1:] if args.command[:1] == ["--"] else args.command
    if not command:
        parser.error("a command is required")
    path = lock_path(environ)
    if environ.get(HELD) == path:
        return run(command, environ)
    queued = time.monotonic()
    descriptor, holder = acquire(path, not args.no_wait, lambda line: print(line, flush=True))
    if descriptor is None:
        print("operation lock busy: test gate, held by %s" % holder, flush=True)
        return BUSY
    try:
        started = time.monotonic()
        print("release-gate: lock wait=%.3fs" % (started - queued), flush=True)
        environ[HELD] = path
        status = run(command, environ)
        print("release-gate: execution=%.3fs exit=%d" % (time.monotonic() - started, status), flush=True)
        return status
    finally:
        os.close(descriptor)


if __name__ == "__main__":
    sys.exit(main())
