"""The commit a change is measured from: where the commit being made forks from the integration base.

    python3 scripts/ci/fork_point.py <base>

A merge in progress counts as made. Its commit will have each MERGE_HEAD as a parent beside HEAD, so what it brings in
from the base is not the branch's own change; what it brings in from any other branch is. A base with merge commits can
have several best common ancestors with it; git then names one of them.
"""

from pathlib import Path
import subprocess
import sys


def fork_point(root, base):
    """The fork point of base and the commit being made in the checkout at root."""
    def git(*args):
        return subprocess.check_output(["git", "-C", root, *args], text=True).strip()

    merge = Path(root, git("rev-parse", "--git-path", "MERGE_HEAD"))  # one line for each commit being merged
    parents = ["HEAD", *(merge.read_text().split() if merge.exists() else ())]
    # Of more than two commits, git merge-base takes the first and a merge of the others that need not exist.
    return git("merge-base", "--end-of-options", base, *parents)


if __name__ == "__main__":
    print(fork_point(Path.cwd(), sys.argv[1]))
