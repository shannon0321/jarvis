#!/bin/sh
# The record of a passed release gate: the ref refs/release-gate/<tree>, named after the tree of the code that passed.
# Every worktree of a clone shares its refs, and no branch push takes this one along. It stands for the code and not for a
# commit: the same files under another message keep it, and any other content needs a gate of its own.
# Usage: sh scripts/test/gate_record.sh tree            print the checkout's tree; fails when it has uncommitted changes
#        sh scripts/test/gate_record.sh write <tree>    release-gate.sh does this once that tree passed
#        sh scripts/test/gate_record.sh check <commit>  fails, and says what to run, when that code has no passing run
set -eu
case "${1:-}" in
tree)
    changes=$(git status --porcelain --untracked-files=normal) # on its own, so that a git that fails ends it here
    if [ -n "$changes" ]; then
        echo "release gate: the checkout has uncommitted changes, so its code has no tree to go by:" >&2
        printf '%s\n' "$changes" | sed -n '1,20s/^/    /p; 21s/.*/    .../p' >&2
        echo "Commit them, or take away what does not belong there." >&2
        exit 1
    fi
    git rev-parse --verify 'HEAD^{tree}'
    ;;
write)
    git update-ref "refs/release-gate/$2" "$2"
    ;;
check)
    tree=$(git rev-parse --verify "$2^{tree}")
    if ! git show-ref --verify --quiet "refs/release-gate/$tree"; then
        echo "release gate: no passing run for the code of $(git rev-parse --short "$2"). On a clean checkout of it run:" >&2
        echo "    sh scripts/test/release-gate.sh" >&2
        exit 1
    fi
    ;;
*)
    echo "usage: gate_record.sh tree | write <tree> | check <commit>" >&2
    exit 2
    ;;
esac
