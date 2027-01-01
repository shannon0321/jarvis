"""Publish the installed Hub programs as a verified generation and retire old releases, under the publisher's lock.

A release is a folder of releases/hub whose name carries the commit or the time of a build: a generation published here
(hub-<commit>) or a copy made by hand (hot-<version>, rollback-<commit>-before-<commit>). What has to stay beside them
(diagnostic-maps, sqlite-cutover, web.prev, nodes.prev) carries neither.
"""
from contextlib import suppress
import fcntl
import hashlib
from itertools import islice
import json
import os
from pathlib import Path
import re
import stat
import tempfile
import time


PROGRAMS = ("personad", "persona-hub", "persona-manager")
RECEIPT = "verified.json"
# A commit, as git log or git describe writes it, or a build time.
BUILD = re.compile(r"(?<![0-9A-Za-z])g?([0-9a-f]{7,40})(?![0-9A-Za-z])")
KEEP = 3
WEEK_NS = 7 * 24 * 3600 * 10**9
PROC = Path("/proc")
SYSTEMD = Path("/etc/systemd")


def digest(path):
    if not stat.S_ISREG(path.lstat().st_mode):
        raise ValueError("expected a regular release file")
    with path.open("rb") as stream:
        check = hashlib.sha256()
        for block in iter(lambda: stream.read(1024 * 1024), b""):
            check.update(block)
        return check.hexdigest()


def verified(directory):
    if not stat.S_ISDIR(directory.lstat().st_mode):
        return None
    if {entry.name for entry in directory.iterdir()} != {*PROGRAMS, RECEIPT}:
        return None
    receipt = directory / RECEIPT
    if not stat.S_ISREG(receipt.lstat().st_mode) or receipt.stat().st_size > 4096:
        return None
    record = json.loads(receipt.read_bytes())
    if not isinstance(record, dict) or set(record) != {"commit", "sha256", "verified_ns"}:
        return None
    if directory.name != "hub-" + str(record["commit"]) or type(record["verified_ns"]) is not int:
        return None
    if record["sha256"] != {name: digest(directory / name) for name in PROGRAMS}:
        return None
    return record["verified_ns"]


def walk(folder, passed_over=FileNotFoundError):
    """Every entry below a folder, parents before children. A link is an entry, never a way in. A folder that cannot
    be listed counts as empty when the error is one to pass over."""
    with suppress(passed_over), os.scandir(folder) as entries:
        for entry in entries:
            yield entry
            if entry.is_dir(follow_symlinks=False):
                yield from walk(entry.path, passed_over)


def tree(folder):
    """The folder and all it contains as (path, lstat), parents before children."""
    return [(folder, folder.lstat())] + [(entry.path, entry.stat(follow_symlinks=False)) for entry in walk(folder)]


def last_change(contents):
    return max(info.st_mtime_ns for _, info in contents)


def identity(info):
    return info.st_dev, info.st_ino


def inventory(directory):
    """The releases here. A copy made by hand counts only where /proc can show who still uses it."""
    return [Path(entry.path) for entry in os.scandir(directory)
            if entry.is_dir(follow_symlinks=False) and BUILD.search(entry.name)
            and re.fullmatch(r"[\w.-]*\w", entry.name, re.ASCII)
            and (entry.name.startswith("hub-") or (PROC / "self").is_dir())]


def named(text, names):
    """Which of these releases a text or a path names, each as a word of its own."""
    return names.intersection(word.rstrip(".-") for word in re.split(r"[^\w.-]+", text))


def pinned(directory, names):
    """The releases and full commits that the pointers and receipts beside the releases name."""
    def read(text):
        return named(text, names).union(re.findall(r"[0-9a-f]{40}", text))

    # Resolve references conservatively. An unreadable pointer or unfinished
    # transition leaves all releases in place.
    pins = set()
    for entry in directory.iterdir():
        if entry.is_symlink():
            pins |= read(str(entry.resolve(strict=True)))
        elif entry.name == "source-state.json" or (
                entry.name == "previous" and (entry / "source-state.json").is_file()):
            receipt = entry / "source-state.json" if entry.name == "previous" else entry
            state = json.loads(receipt.read_bytes())
            if state.get("pending") or state.get("migration") or not state.get("active"):
                return None
            for generation in (state["active"], state.get("previous")):
                if generation:
                    pins.update(role["folder"] for role in generation["roles"].values())
                    for packages in generation.get("packages", {}).values():
                        pins.update(record["folder"] for record in packages.values())
                    for peer in generation.get("return_peers", {}).values():
                        pins.update(peer[key]["folder"] for key in ("before", "after"))
        elif entry.name == "sqlite-cutover":
            for plan in entry.iterdir():
                if plan.is_symlink() or not re.fullmatch("[0-9a-f]{40}", plan.name):
                    return None
                if not (plan / "sqlite-authoritative").is_file() or (
                        plan / "activate-manager").read_text().strip() != plan.name:
                    return None
                pins.add(plan.name)
                for receipt in plan.glob("*.json"):
                    pins |= read(receipt.read_text())
        elif entry.name.endswith(".prev"):
            continue
        elif entry.name != ".publish.lock" and entry.is_file():
            if entry.stat().st_size > 65536:
                return None
            refs = read(entry.read_bytes().decode("ascii", errors="replace"))
            if not refs and entry.stem in ("current", "rollback", "pending", "switching"):
                return None
            pins |= refs
        elif entry.name in ("current", "rollback", "pending", "switching"):
            return None
    return pins


def refers(pins, name):
    """Whether a pin is this release or the full commit that its name abbreviates."""
    return name in pins or any(pin.startswith(build) for build in BUILD.findall(name) for pin in pins)


def unit_folders():
    """Where the services of this user and of this machine are defined."""
    config = Path(os.environ.get("XDG_CONFIG_HOME") or Path.home() / ".config")
    data = Path(os.environ.get("XDG_DATA_HOME") or Path.home() / ".local/share")
    return config / "systemd/user", data / "systemd/user", SYSTEMD / "user", SYSTEMD / "system"


def linked(home, names):
    """The releases that a link anywhere in the state root, or a systemd unit, leads to from outside."""
    found = set()
    inside = os.path.join(home, "releases/hub", "")
    for root in (home, *unit_folders()):
        for entry in walk(root, OSError):
            # A link that stays within its own release is part of the copy.
            own = entry.path[len(inside):].split("/")[0] if entry.path.startswith(inside) else ""
            with suppress(OSError):  # gone by now, or closed to this user and so to the services it runs
                if entry.is_symlink():
                    found |= named(os.readlink(entry.path) + "\n" + os.path.realpath(entry.path), names) - {own}
                if root != home and entry.is_file():
                    found |= named(Path(entry.path).read_text(errors="replace"), names)
    return found


def in_use(home):
    """Identities of the installed programs and of all that a readable process runs, works in, has open or maps."""
    found = {identity(file.stat()) for file in (home / "bin").iterdir() if file.is_file()}
    for process in PROC.glob("[0-9]*"):
        links = [process / "exe", process / "cwd"]
        with suppress(OSError):
            links += (process / "fd").iterdir()
        for link in links:
            with suppress(OSError):
                found.add(identity(link.stat()))
        with suppress(OSError):
            for line in (process / "maps").read_text(errors="replace").splitlines():
                device, inode = line.split(maxsplit=5)[3:5]
                major, minor = device.split(":")
                found.add((os.makedev(int(major, 16), int(minor, 16)), int(inode)))
    return found


def expired(home, releases, pins):
    """Each release that may go, with its contents: not among the newest, unchanged for a week and used nowhere."""
    changed = {release: last_change(tree(release)) for release in releases}
    releases = sorted(releases, key=changed.get, reverse=True)
    generations = (release for release in releases if release.name.startswith("hub-") and verified(release) is not None)
    newest = {*releases[:KEEP], *islice(generations, KEEP)}
    week_ago = time.time_ns() - WEEK_NS
    old = [release for release in releases
           if release not in newest and changed[release] < week_ago and not refers(pins, release.name)
           # A generation that does not match its receipt is evidence.
           and (not release.name.startswith("hub-") or verified(release) is not None)]
    if not old:
        return
    links = linked(home, {release.name for release in releases})
    busy = in_use(home)
    for release in old:
        contents = tree(release)
        if not (release.name in links or last_change(contents) >= week_ago
                or busy.intersection(identity(info) for _, info in contents)):
            yield release, contents


def publish_backup(home, stream, proof):
    """Called only by the lock holder after a successful full Hub deployment. Returns the names of the retired
    releases, None when the backup is not verified or a transition is unfinished."""
    directory = home / "releases/hub"
    if directory.resolve() != home.resolve() / "releases/hub":
        return None
    if not os.path.samestat(os.fstat(stream.fileno()), (directory / ".publish.lock").lstat()):
        return None
    fcntl.flock(stream, fcntl.LOCK_EX | fcntl.LOCK_NB)
    commit, *checks = proof.split()
    if commit == "source":
        state = json.loads((directory / "source-state.json").read_bytes())
        active = state.get("active")
        if not active or state.get("pending") or checks != [active["commit"], active["tree"]]:
            return None
        for name, role in active["roles"].items():
            if name != "web" and digest(home / role["path"]) != role["file_sha256"]:
                return None
        return retire(home, directory, active["commit"])
    if not re.fullmatch("[0-9a-f]{40}", commit) or len(checks) != len(PROGRAMS):
        return None
    expected = dict(zip(PROGRAMS, checks))
    installed = home / "bin"
    if installed.is_symlink() or expected != {name: digest(installed / name) for name in PROGRAMS}:
        return None
    target = directory / ("hub-" + commit)
    if not os.path.lexists(target):
        # Installed programs are replaced by rename. Pin those inodes without
        # copying the binaries and never follow a program alias or a .prev.
        with tempfile.TemporaryDirectory(dir=directory, prefix=".staging-") as tmp:
            stage = Path(tmp)
            for name in PROGRAMS:
                os.link(installed / name, stage / name, follow_symlinks=False)
            record = dict(commit=commit, sha256=expected, verified_ns=time.time_ns())
            (stage / RECEIPT).write_text(json.dumps(record) + "\n")
            stage.rename(target)
    if verified(target) is None or json.loads((target / RECEIPT).read_bytes())["sha256"] != expected:
        return None
    return retire(home, directory, commit)


def retire(home, directory, commit):
    releases = inventory(directory)
    pins = pinned(directory, {release.name for release in releases})
    if pins is None:
        return None
    retired = []
    for release, contents in expired(home, releases, pins | {commit}):
        # Only what was just listed goes, children first. A file that arrived since then keeps its folder.
        for path, info in reversed(contents):
            (os.rmdir if stat.S_ISDIR(info.st_mode) else os.unlink)(path)
        retired.append(release.name)
    return retired


def finish_backup(home, stream, proof):
    if proof:
        try:
            retired = publish_backup(home, stream, proof)
            outcome = ("skipped (unverified backup or unfinished transition)" if retired is None
                       else f"done ({len(retired)} retired)")
        except (OSError, ValueError, RuntimeError) as exc:
            outcome = f"skipped ({type(exc).__name__})"
        print("Hub backup retention " + outcome, flush=True)
