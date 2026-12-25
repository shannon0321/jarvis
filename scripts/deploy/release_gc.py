"""Keep three verified Hub program generations under the publisher's lock."""
import fcntl
import hashlib
import json
import os
from pathlib import Path
import re
import stat
import tempfile
import time


PROGRAMS = ("personad", "persona-hub", "persona-manager")
RECEIPT = "verified.json"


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


def protected_commits(directory):
    # Resolve references conservatively. An unreadable pointer or unfinished
    # transition leaves all generations in place.
    pins = set()
    for entry in directory.iterdir():
        if entry.is_symlink():
            pins.update(re.findall(r"[0-9a-f]{40}", str(entry.resolve(strict=True))))
        elif entry.name == "sqlite-cutover":
            for plan in entry.iterdir():
                if plan.is_symlink() or not re.fullmatch("[0-9a-f]{40}", plan.name):
                    return None
                if not (plan / "sqlite-authoritative").is_file() or (
                        plan / "activate-manager").read_text().strip() != plan.name:
                    return None
                pins.add(plan.name)
        elif entry.name.endswith(".prev"):
            continue
        elif entry.name != ".publish.lock" and entry.is_file():
            if entry.stat().st_size > 65536:
                return None
            refs = re.findall(r"[0-9a-f]{40}", entry.read_bytes().decode("ascii", errors="replace"))
            if not refs and entry.stem in ("current", "rollback", "pending", "switching"):
                return None
            pins.update(refs)
        elif entry.name in ("current", "rollback", "pending", "switching"):
            return None
    return pins


def publish_backup(home, stream, proof):
    """Called only by the lock holder after a successful full Hub deployment."""
    directory = home / "releases/hub"
    if directory.resolve() != home.resolve() / "releases/hub":
        return
    if not os.path.samestat(os.fstat(stream.fileno()), (directory / ".publish.lock").lstat()):
        return
    fcntl.flock(stream, fcntl.LOCK_EX | fcntl.LOCK_NB)
    commit, *checks = proof.split()
    if not re.fullmatch("[0-9a-f]{40}", commit) or len(checks) != len(PROGRAMS):
        return
    expected = dict(zip(PROGRAMS, checks))
    installed = home / "bin"
    if installed.is_symlink() or expected != {name: digest(installed / name) for name in PROGRAMS}:
        return
    target = directory / ("hub-" + commit)
    if os.path.lexists(target):
        if verified(target) is None or json.loads((target / RECEIPT).read_bytes())["sha256"] != expected:
            return
    else:
        # Installed programs are replaced by rename. Pin those inodes without
        # copying the binaries and never follow a program alias or a .prev.
        with tempfile.TemporaryDirectory(dir=directory, prefix=".staging-") as tmp:
            stage = Path(tmp)
            for name in PROGRAMS:
                os.link(installed / name, stage / name, follow_symlinks=False)
            record = dict(commit=commit, sha256=expected, verified_ns=time.time_ns())
            (stage / RECEIPT).write_text(json.dumps(record) + "\n")
            stage.rename(target)
    pins = protected_commits(directory)
    if pins is None:
        return
    generations = []
    for candidate in directory.iterdir():
        if re.fullmatch(r"hub-[0-9a-f]{40}", candidate.name):
            stamp = verified(candidate)
            if stamp is not None:
                generations.append((stamp, candidate))
                if any(os.path.samefile(candidate / name, installed / name) for name in PROGRAMS):
                    pins.add(candidate.name[4:])
    if not any(candidate == target for _, candidate in generations):
        return
    for stamp, candidate in sorted(generations, reverse=True)[3:]:
        key = candidate.name[4:]
        if key in pins or candidate == target:
            continue
        # Only unlink exact inventory entries, never recursively delete a tree.
        info = candidate.lstat()
        fd = os.open(candidate, os.O_DIRECTORY | os.O_NOFOLLOW)
        try:
            if not os.path.samestat(os.fstat(fd), info) or verified(candidate) != stamp:
                continue
            for name in (RECEIPT, *PROGRAMS):
                os.unlink(name, dir_fd=fd)
        finally:
            os.close(fd)
        candidate.rmdir()


def finish_backup(home, stream, proof):
    if proof:
        try:
            publish_backup(home, stream, proof)
        except (OSError, ValueError, RuntimeError) as exc:
            print(f"Hub backup retention skipped ({type(exc).__name__})", flush=True)
