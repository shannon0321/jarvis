#!/bin/sh
# Tier 0 (about 30 s with warm build caches): the static gates, which check-fast.sh runs before its golden. Formatting,
# root package growth and CLI channels against the integration base, English-only prompts, documentation links, the
# product's former name, the privacy scan of what the branch and the working tree change on top of the base, then the
# breaks only a compiler or a typechecker sees: go build and go vet of the server module and the web app's types. Between
# those run the only tests of this tier: the layering rules (internal/archguard) and the contract tests.
# Usage: sh scripts/test/tier0.sh [base]; the base defaults to origin/main, else the local main, as in check-fast.sh.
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

# Under the release build tags, from the shared build cache; server_test_env.py keeps the tests off the live profile.
gogate() {
    echo "tier0: go $1 ${2}"
    step=$1 packages=$2
    shift 2
    (cd server && python3 -I ../scripts/test/server_test_env.py -- go "$step" -tags "$tags" "$@" $packages)
}
tags=$(cat server/build-tags.txt)
gogate build ./...
gogate vet ./...

# The contract tests hold the code to what other parts, other versions and models read of it. A change can break one far
# from the packages it touches, which are all that tier1.sh tests, so they always run. prompts and mcpserver hold little
# else and run whole. hub and assistant are too large for that: a test there is one when it, from its func line to the
# next, mentions a golden, the wire samples or a ceiling on declared bytes.
contracts=$(awk '
    /^func / { test = "" }
    /^func Test/ { test = $2; sub(/[^A-Za-z0-9_].*/, "", test) }
    test && /[Gg]olden|GOLDEN|WireSamples|BytesBudget|AgyDeclareBytes/ { names = names "|" test; test = "" }
    END { print substr(names, 2) }' server/internal/hub/*_test.go server/internal/assistant/*_test.go)
# The three suites need nothing of each other and run side by side. The last line names all that broke in any of them.
echo "tier0: layering and contract tests"
logs=$(mktemp -d)
trap 'rm -rf "$logs"' EXIT
gogate test "./internal/archguard ./internal/prompts ./internal/mcpserver" -count=1 >"$logs/1" 2>&1 & suites=$!
gogate test "./internal/hub ./internal/assistant" -count=1 -run "^($contracts)\$" >"$logs/2" 2>&1 & suites="$suites $!"
python3 scripts/test/test_wire_schema.py >"$logs/3" 2>&1 & suites="$suites $!"
broken=
for suite in $suites; do wait "$suite" || broken=1; done
cat "$logs"/*
if [ -n "$broken" ]; then
    echo "tier0: layering and contract tests failed:" \
        $(sed -nE 's/^(--- FAIL|FAIL|ERROR): ([^ ]+).*/\2/p' "$logs"/*) >&2
    exit 1
fi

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
