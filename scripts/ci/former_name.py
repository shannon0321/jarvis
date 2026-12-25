"""Keep the product's former name out of the repository.

It stays only where another version or stored data still reads it (AGENTS/11-naming-and-modules.md). The project is
published under that name, so its repository and Go module path, the identifier Mac builds are signed under and the
root documents that introduce it (PROJECT, PROJECT_DOCS) do not count.
former_name_baseline.json counts the lines of each such file. The record only shrinks: a file it does not name, or one
with more lines than it says, fails. After removing some, `python3 scripts/ci/former_name.py --shrink` writes the rest.
"""
import json
from pathlib import Path
import re
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[2]
RECORD = Path(__file__).with_name("former_name_baseline.json")
NAME = "jarvis"
SELF = "scripts/ci/former_name.py"
PROJECT = re.compile(r"(?<![\w-])shannon0321/jarvis|com\.shannon0321\.jarvis|\bJARVIS_REPO_URL\b", re.IGNORECASE)
PROJECT_DOCS = {"LICENSE", "NOTICE", "README.md", "SECURITY.md"}


def git(*args):
    return subprocess.run(["git", "-C", str(ROOT), *args], capture_output=True, text=True, errors="replace",
                          check=False).stdout


def holds(path, line):
    """Whether a line of path holds the former name as more than the published project's own name."""
    return path not in PROJECT_DOCS and NAME in PROJECT.sub("", line).lower()


def found():
    """The lines that hold the name, by file, in what git tracks or would add; a path that holds it counts too."""
    counts = {}
    for record in git("grep", "--untracked", "-I", "-i", "-n", "-z", NAME).split("\n"):
        if not record:
            continue
        path, _, line = record.split("\0", 2)
        if holds(path, line):
            counts[path] = counts.get(path, 0) + 1
    for path in git("ls-files", "--cached", "--others", "--exclude-standard").splitlines():
        if NAME in path.lower() and (ROOT / path).exists():
            counts[path] = counts.get(path, 0) + 1
    counts.pop(SELF, None)
    return counts


def problems(counts, record):
    for path, count in sorted(counts.items()):
        if path not in record:
            yield f"{path}: holds the product's former name; say Persona, or Main chat for the main conversation"
        elif count > record[path]:
            yield f"{path}: {count} lines hold the product's former name, {record[path]} before"


def shrunk(counts, record):
    return {path: min(counts[path], count) for path, count in sorted(record.items()) if path in counts}


def main(args):
    counts, record = found(), json.loads(RECORD.read_text(encoding="utf-8"))
    if args == ["--shrink"]:
        record = shrunk(counts, record)
        RECORD.write_text(json.dumps(record, indent=1) + "\n", encoding="utf-8")
    errors = list(problems(counts, record))
    for error in errors:
        print(f"former name: {error}", file=sys.stderr)
    if errors:
        return 1
    print(f"former name: {sum(counts.values())} lines in {len(counts)} compatibility files, none new")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
