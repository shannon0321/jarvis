#!/bin/sh
# Tier 0 (about 30 s with warm build caches): the static gates, which check-fast.sh runs before its golden. Formatting,
# root package growth and CLI channels against the integration base, English-only prompts, documentation links, the
# product's former name, the privacy scan of what the branch and the working tree change on top of the base, then the
# breaks only a compiler or a typechecker sees: go build and go vet of the server module, its layering rules
# (internal/archguard) and the web app's types. Usage: sh scripts/test/tier0.sh [base]; the base defaults to origin/main, else the local main, as in
# check-fast.sh.
set -eu
cd "$(dirname "$0")/../.."

base=${1:-}
if [ -z "$base" ]; then
    base=refs/heads/main
    if git rev-parse --verify --quiet 'refs/remotes/origin/main^{commit}' >/dev/null; then
        base=refs/remotes/origin/main
    fi
fi

python3 scripts/ci/gofmt.py server sdk/go
python3 scripts/ci/root_package_growth.py --base "$base"
python3 scripts/ci/cli_channels.py --base "$base"
python3 scripts/ci/prompt_language_ratchet.py
python3 scripts/ci/documentation.py
python3 scripts/ci/former_name.py
python3 scripts/privacy_check.py --range "$base..HEAD" --worktree

# Under the release build tags, from the shared build cache; server_test_env.py keeps the archguard test off the live
# profile.
gogate() {
    echo "tier0: go $1 ${2}"
    step=$1 packages=$2
    shift 2
    (cd server && python3 -I ../scripts/test/server_test_env.py -- go "$step" -tags "$tags" "$@" "$packages")
}
tags=$(cat server/build-tags.txt)
gogate build ./...
gogate vet ./...
gogate test ./internal/archguard -count=1

fork=$(python3 scripts/ci/fork_point.py "$base")
if [ -x web/node_modules/.bin/tsc ]; then
    echo "tier0: web typecheck (tsc -b)"
    if ! (cd web && ./node_modules/.bin/tsc -b); then
        echo "tier0: web typecheck failed; after a dependency change, run npm ci --no-audit --no-fund in web/ first" >&2
        exit 1
    fi
elif { git diff --name-only --no-renames "$fork" --; git ls-files --others --exclude-standard; } |
    grep -qE '^(web|spec|schema)/'; then
    echo "tier0: web, spec or schema files changed but web/node_modules is missing, so they cannot be typechecked:" \
        "run npm ci --no-audit --no-fund in web/" >&2
    exit 1
else
    echo "tier0: web typecheck skipped: no web/node_modules, and no change under web/, spec/ or schema/"
fi
