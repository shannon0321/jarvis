"""Hold every package under server/internal to the size policy, against the integration base.

A package is one directory's production Go files: every non-test .go file, whatever its build constraints, as
archguard reads them. It stays within 80 files and 15,000 lines. A package already above either ceiling at the fork
point of HEAD and the base adds no production file: new code goes into a package of its own
(AGENTS/02-server-architecture.md). Only internal/proto may add features_<domain>.go files, where
proto/features_test.go puts each new feature flag. An oversized package's lines may grow by max(5 %, 300); past that
the gate prints a warning and still passes. HEAD is read from the working tree, so uncommitted and untracked files
count. Import boundaries are archguard's TestPackageRules.
"""

import argparse
from collections import namedtuple
from concurrent.futures import ThreadPoolExecutor
import os
from pathlib import Path
import re
import subprocess


INTERNAL = "server/internal"
MAX_FILES, MAX_LINES = 80, 15000
# How far an oversized package's lines may grow before the gate warns: a share of its size, or a floor.
BUFFER_PERCENT, BUFFER_LINES = 5, 300
# Files an oversized package may still add.
ADDABLE = {"internal/proto": re.compile(r"features_[a-z0-9]+(?:_[a-z0-9]+)*\.go")}
# The integration base when none is given: the shared trunk, or the local one offline.
BASES = ("refs/remotes/origin/main", "refs/heads/main")

Size = namedtuple("Size", "files lines addable")


def production_file(name):
    return name.endswith(".go") and not name.endswith("_test.go") and not name.startswith((".", "_"))


def lines(data):
    return data.count(b"\n") + int(bool(data) and not data.endswith(b"\n"))


def tally(package, files):
    """The Size of a package from (file name, line count) of its production files."""
    addable = ADDABLE.get(package)
    return Size(len(files), sum(count for _, count in files),
                sum(1 for name, _ in files if addable and addable.fullmatch(name)))


def oversized(size):
    return size.files > MAX_FILES or size.lines > MAX_LINES


def judge(now, then):
    """("fail" | "warn" | "ok", text) for a package above a ceiling now, given its size at the base."""
    if not oversized(then):
        return "fail", (f"{now.files} production files and {now.lines} lines, over the ceiling of {MAX_FILES} files "
                        f"and {MAX_LINES} lines; put new code in a package of its own (AGENTS/02-server-architecture.md)")
    buffer = max(then.lines * BUFFER_PERCENT // 100, BUFFER_LINES)
    grown = now.lines - then.lines
    text = f"{now.files - then.files:+d} files, {grown:+d} lines (warning past {buffer:+d})"
    if now.files - now.addable > then.files - then.addable:
        return "fail", text + ("; an oversized package adds no production file, put new code in a package of its "
                               "own (AGENTS/02-server-architecture.md)")
    if grown > buffer:
        return "warn", text + "; move code out of this package before it grows further"
    return "ok", text


def worktree_sizes(root):
    """The Size of every package under server/internal in the working tree."""
    found = []
    top = Path(root, INTERNAL)
    for directory, subdirectories, names in os.walk(top):
        subdirectories[:] = [d for d in subdirectories if d != "testdata" and not d.startswith((".", "_"))]
        relative = Path(directory).relative_to(top).as_posix()
        package = "internal" if relative == "." else "internal/" + relative
        found.extend((package, name, Path(directory, name)) for name in names if production_file(name))
    # Opening a file costs more than reading it here; a few threads hide most of that wait.
    with ThreadPoolExecutor(8) as pool:
        counts = pool.map(lambda path: lines(path.read_bytes()), [path for *_, path in found])
        packages = {}
        for (package, name, _), count in zip(found, counts):
            packages.setdefault(package, []).append((name, count))
    return {package: tally(package, files) for package, files in packages.items()}


def base_sizes(root, commit, packages):
    """The Size of each package at commit; a package the commit lacks has none."""
    directories = {"server/" + package: package for package in packages}
    if not directories:
        return {}
    listing = subprocess.run(["git", "-C", root, "ls-tree", "-r", "-z", commit, "--", *(d + "/" for d in directories)],
                             capture_output=True, check=True).stdout
    wanted = []
    for entry in filter(None, listing.split(b"\0")):
        meta, path = entry.split(b"\t", 1)
        _, kind, oid = meta.split()
        directory, _, name = os.fsdecode(path).rpartition("/")
        if kind == b"blob" and directory in directories and production_file(name):
            wanted.append((directories[directory], name, oid))
    batch = subprocess.run(["git", "-C", root, "cat-file", "--batch"], input=b"".join(oid + b"\n" for *_, oid in wanted),
                           capture_output=True, check=True).stdout
    found, at = {package: [] for package in packages}, 0
    for package, name, _ in wanted:
        header = batch.index(b"\n", at)
        size = int(batch[at:header].split()[2])
        found[package].append((name, lines(batch[header + 1:header + 1 + size])))
        at = header + 2 + size  # the contents end with a line feed of the batch format
    return {package: tally(package, files) for package, files in found.items()}


def compare(root, base=None):
    """(fork point, {package: (verdict, text)}) for every package above a ceiling in the working tree."""
    def git(*args):
        return subprocess.check_output(["git", "-C", root, *args]).decode().strip()

    if base is None:
        refs = git("for-each-ref", "--format=%(refname)", *BASES).split()
        base = next((ref for ref in BASES if ref in refs), None)
        if base is None:
            raise ValueError("specify --base when the checkout has no main ref")
    commit = git("merge-base", "HEAD", git("rev-parse", "--verify", "--end-of-options", base + "^{commit}"))
    now = {package: size for package, size in worktree_sizes(root).items() if oversized(size)}
    then = base_sizes(root, commit, sorted(now))
    return commit, {package: judge(now[package], then[package]) for package in sorted(now)}


def main(argv=None, root=None):
    """Print each oversized package's verdict; 1 when one fails (a warning passes)."""
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--base")
    args = parser.parse_args(argv)
    sha, verdicts = compare(root or Path.cwd(), args.base)
    for package, (verdict, text) in verdicts.items():
        print({"fail": "error: ", "warn": "warning: "}.get(verdict, "") + f"{package} vs {sha[:12]}: {text}")
    return int(any(verdict == "fail" for verdict, _ in verdicts.values()))


if __name__ == "__main__":
    raise SystemExit(main())
