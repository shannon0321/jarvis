#!/usr/bin/env python3
"""Run server tests in an isolated environment with bounded Go concurrency.

GOMAXPROCS defaults to 2, which also sets Go's default -p. GO_TEST_P overrides
the package limit, and an explicit -p on the command takes precedence.
GO_TEST_JOBS defaults to one process per split package.
PERSONA_TEST_TMPDIR, then TMPDIR on Linux, can select a trusted scratch directory.
When the checkout or home is on a separate mount, sandboxes stay off the root filesystem.
"""
import argparse
from contextlib import suppress
import json
import os
from pathlib import Path
import signal
import stat
import subprocess
import sys
import tempfile

# Shared with the Go test binaries, including the launchers of every declared engine.
HOST = json.loads((Path(__file__).resolve().parents[2] / "server/internal/testhome/host.json").read_text())
RUNTIME_PREFIXES = ("PERSONA_", "JARVIS_", "_PERSONA_", "PG", "TODO_REPOSITORY_QA", *HOST["prefixes"])
PROFILE_VARIABLES = set(HOST["variables"])
PROXY_VARIABLES = {key for key in PROFILE_VARIABLES if key.endswith("_PROXY")}
PROGRAMS = HOST["programs"]


def clean_environment(environment):
    cleaned = {key: value for key, value in environment.items()
               if not key.upper().startswith(RUNTIME_PREFIXES) and key.upper() not in PROFILE_VARIABLES}
    roots = [Path(value).expanduser().resolve() for key, value in environment.items()
             if key in {"PERSONA_HOME", "JARVIS_HOME"} and value]
    if home := environment.get("HOME"):
        roots.extend(Path(home).resolve() / name for name in (".persona", ".claude", ".codex", ".gemini", ".ssh"))
    if "PATH" in cleaned:
        entries = []
        for entry in cleaned["PATH"].split(os.pathsep):
            if not os.path.isabs(entry):
                continue
            path = Path(entry).expanduser().resolve()
            if any(path == root or root in path.parents for root in roots):
                continue
            entries.append(entry)
        cleaned["PATH"] = os.pathsep.join(entries)
    cleaned.update(TZ="UTC", LC_ALL="C", LANG="C", GIT_CONFIG_NOSYSTEM="1", PYTHONNOUSERSITE="1")
    return cleaned


def is_program(name):
    stem = os.path.splitext(name)[0].lower()
    return any(stem == program or stem.startswith(program + "-") for program in PROGRAMS)


def without_programs(path, directory):
    """Replace each directory holding a private CLI with links to the other tools in it."""
    entries = path.split(os.pathsep)
    for index, entry in enumerate(entries):
        try:
            names = os.listdir(entry) if entry else []
        except OSError:
            continue
        if any(map(is_program, names)):
            links = directory / str(index)
            links.mkdir(parents=True)
            for name in names:
                if not is_program(name):
                    (links / name).symlink_to(os.path.join(entry, name))
            entries[index] = str(links)
    return os.pathsep.join(entries)


def set_test_home(environment, home):
    """Give every suite a private profile, including tools that prefer USERPROFILE."""
    environment.update(HOME=str(home), USERPROFILE=str(home),
                       PATH=without_programs(environment.get("PATH", ""), home / "path"))


def with_trimpath(goflags):
    """GOFLAGS with -trimpath added unless it already sets the flag, -trimpath=false included."""
    if any(flag.lstrip("-").split("=", 1)[0] == "trimpath" for flag in goflags.split()):
        return goflags
    return (goflags + " -trimpath").strip()


OVERFLOW_UID = 65534
UID_MAP = Path("/proc/self/uid_map")


def root_owner(uid):
    """Root, or the overflow uid where this user namespace maps nobody to it: every owner the namespace does not map
    shows as that uid (the host's root owns a rootless container's /), and no process inside can act as it. The same
    rule as the external adapter's (external_adapter_unix.go externalAdapterRootUID)."""
    if uid != OVERFLOW_UID:
        return uid == 0
    try:
        ranges = [line.split() for line in UID_MAP.read_text().splitlines()]
        ranges = [[int(field) for field in fields] for fields in ranges if len(fields) == 3]
    except (OSError, ValueError):
        return False
    return bool(ranges) and not any(inside <= uid < inside + count for inside, _, count in ranges)


def trusted_scratch(candidate, root_device):
    # External adapters verify each ancestor of both the fixture and the test
    # binary. The mount also has to allow executing the test binary.
    try:
        root = candidate.resolve(strict=True)
        info = [path.stat() for path in (root, *root.parents)]
        filesystem = os.statvfs(root)
    except OSError:
        return None
    if root_device is not None and info[0].st_dev == root_device:
        return None
    if filesystem.f_flag & getattr(os, "ST_NOEXEC", 0) or not os.access(root, os.W_OK | os.X_OK):
        return None
    if all(stat.S_ISDIR(p.st_mode) and (p.st_uid == os.geteuid() or root_owner(p.st_uid)) and
           (not p.st_mode & 0o022 or root_owner(p.st_uid) and p.st_mode & stat.S_ISVTX)
           for p in info):
        return root


def workspace_mount():
    root_device = Path("/").stat().st_dev
    for directory in (Path.cwd(), Path.home()):
        with suppress(OSError):
            path = directory.resolve(strict=True)
            if path.stat().st_dev != root_device:
                for parent in (path, *path.parents):
                    if parent.is_mount():
                        return parent, root_device
    return None, None


def trusted_test_temp_root(environment):
    mount, root_device = workspace_mount()
    if requested := environment.get("PERSONA_TEST_TMPDIR"):
        if root := trusted_scratch(Path(requested), root_device):
            return root
        location = " off the root filesystem" if mount is not None else ""
        raise ValueError(f"PERSONA_TEST_TMPDIR must name a trusted writable directory that permits execution{location}")
    # Keep Apple's long per-user TMPDIR out of Unix socket paths. Use the short
    # platform default or an explicit PERSONA_TEST_TMPDIR on macOS.
    if sys.platform.startswith("linux") and (requested := environment.get("TMPDIR")):
        if root := trusted_scratch(Path(requested), root_device):
            return root
        if mount is None:
            raise ValueError("TMPDIR must name a trusted writable directory that permits execution")
    candidates = (Path("/tmp"), Path("/var/tmp"), Path.home())
    if mount is not None:
        candidates = (mount / "tmp", *candidates)
    for candidate in candidates:
        if root := trusted_scratch(candidate, root_device):
            return root
    if mount is not None:
        if root := trusted_scratch(Path("/dev/shm"), root_device):
            filesystem = os.statvfs(root)
            # Allow three concurrent scratch allocations of about 5 GiB each.
            if filesystem.f_bavail * filesystem.f_frsize >= 16 << 30:
                return root
        raise ValueError("set PERSONA_TEST_TMPDIR to a trusted scratch directory off the root filesystem")
    raise ValueError("no trusted temporary directory for server tests")


def set_go_build_environment(parent, environment):
    # Resolve only build/toolchain cache locations before replacing HOME. Never carry the service profile into Go.
    # Toolchain resolution may need the parent's network route; only test children
    # must not inherit it. Keep runtime/profile isolation in both environments.
    toolchain_environment = dict(environment)
    toolchain_environment.update({key: value for key, value in parent.items() if key.upper() in PROXY_VARIABLES})
    result = subprocess.run(["go", "env", "-json", "GOCACHE", "GOMODCACHE", "GOPATH", "GOFLAGS", "GOTOOLCHAIN"],
                            env=toolchain_environment, capture_output=True, text=True, timeout=30)
    if result.returncode:
        raise ValueError("could not resolve Go build cache locations")
    caches = json.loads(result.stdout)
    if not isinstance(caches, dict):
        raise ValueError("invalid Go build cache locations")
    for key in ("GOCACHE", "GOMODCACHE", "GOPATH"):
        value = caches.get(key)
        if not isinstance(value, str) or not value:
            raise ValueError("invalid Go build cache locations")
        environment[key] = value
    gotoolchain = caches.get("GOTOOLCHAIN") or ""
    if not isinstance(gotoolchain, str):
        raise ValueError("invalid Go toolchain setting")
    if gotoolchain:
        environment["GOTOOLCHAIN"] = gotoolchain
    # The temporary HOME below hides a `go env -w GOFLAGS`, so the effective value goes on explicitly, with -trimpath:
    # without it the cache key holds each checkout's directory and no two checkouts share a compiled package (#10614).
    goflags = caches.get("GOFLAGS") or ""
    if not isinstance(goflags, str):
        raise ValueError("invalid Go build flags")
    goflags = with_trimpath(goflags)
    if packages := environment.get("GO_TEST_P"):
        if not packages.isascii() or not packages.isdecimal() or int(packages) < 1:
            raise ValueError("GO_TEST_P must be a positive integer")
        goflags += f" -p={packages}"
    environment["GOFLAGS"] = goflags


def run_tests(command, environment=None):
    parent = os.environ if environment is None else environment
    environment = clean_environment(parent)
    environment["GOMAXPROCS"] = environment.get("GOMAXPROCS") or "2"
    environment["GO_TEST_JOBS"] = environment.get("GO_TEST_JOBS") or "1"
    temp_dir = trusted_test_temp_root(parent)
    child = interrupted = None

    def interrupt(signum, _frame):
        nonlocal interrupted
        if interrupted is None:
            interrupted = signum
            # Defer interruption until sandbox creation and Popen have returned.
            if child is not None:
                raise SystemExit(128 + signum)

    handlers = {sig: signal.signal(sig, interrupt) for sig in (signal.SIGTERM, signal.SIGINT)}
    # Go makes t.TempDir()'s directories, its build directory and the test binary with the process's umask. Under 002
    # (Ubuntu's default for a user with their own group) they are group-writable, and node's external adapter refuses
    # its own test fixtures there (external_adapter_unix.go). The tests run as on a 022 host (#10280).
    previous = os.umask(0o022)
    os.umask(previous | 0o022)
    try:
        with tempfile.TemporaryDirectory(prefix="pst-", dir=temp_dir) as directory:
            home = Path(directory).resolve()
            temporary = home / "tmp"
            temporary.mkdir()
            environment.update(TMPDIR=str(temporary), TMP=str(temporary), TEMP=str(temporary), GOTMPDIR=str(temporary))
            set_go_build_environment(parent, environment)
            set_test_home(environment, home)
            try:
                if interrupted is not None:
                    return 128 + interrupted
                child = subprocess.Popen(command, env=environment, start_new_session=True)
                if interrupted is not None:
                    raise SystemExit(128 + interrupted)
                status = child.wait()
                child = None
            except SystemExit:
                with suppress(ProcessLookupError):
                    os.killpg(child.pid, interrupted)
                with suppress(subprocess.TimeoutExpired):
                    child.wait(timeout=5)
                # Stop any group member still running before deleting its sandbox.
                with suppress(ProcessLookupError):
                    os.killpg(child.pid, signal.SIGKILL)
                child.wait()
                raise
        return status if interrupted is None else 128 + interrupted
    finally:
        os.umask(previous)
        for sig, handler in handlers.items():
            signal.signal(sig, handler)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("command", nargs=argparse.REMAINDER)
    args = parser.parse_args()
    command = args.command[1:] if args.command[:1] == ["--"] else args.command
    if not command:
        parser.error("a test command is required")
    try:
        return run_tests(command)
    except ValueError as error:
        print(f"server test environment preparation failed: {error}", file=sys.stderr)
        return 1
    except (OSError, subprocess.TimeoutExpired):
        print("server test environment preparation failed; tests were not started", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
