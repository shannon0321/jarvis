#!/bin/sh
# The mandatory fast gate, run by the pre-commit hook: the gates of Tier 0 (scripts/test/tier0.sh: static checks, server
# build and vet, layering and contract tests, web typecheck), then the chat history golden when the change reaches what
# it exercises. Everything is measured against the integration base: the argument, else the shared trunk (origin/main),
# else the local trunk when the checkout has never fetched it.
set -eu
cd "$(dirname "$0")/../.."

base=${1:-}
if [ -z "$base" ]; then
    base=refs/heads/main
    if git rev-parse --verify --quiet 'refs/remotes/origin/main^{commit}' >/dev/null; then
        base=refs/remotes/origin/main
    fi
fi
fork=$(python3 scripts/ci/fork_point.py "$base")

sh scripts/test/tier0.sh "$base"
# The chat history golden only when the change reaches what it exercises (the deploy script always runs it).
if { git diff --name-only --no-renames "$fork" --; git ls-files --others --exclude-standard; } |
    grep -qE '^(server/internal/(assistant|transcript)/|web/src/views/chat/|spec/fixtures/chat-history/|scripts/test/check-chat-golden\.sh$)'; then
    sh scripts/test/check-chat-golden.sh
else
    echo "chat history golden: skipped, no change under its paths"
fi
