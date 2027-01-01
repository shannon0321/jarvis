#!/bin/sh
# Tier 0 checks policy, builds and vets the server, runs layering and contract tests and checks web types.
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

policy() {
    python3 scripts/ci/gofmt.py server sdk/go
    python3 scripts/ci/root_package_growth.py --base "$base"
    python3 scripts/ci/cli_channels.py --base "$base"
    python3 scripts/ci/prompt_language_ratchet.py
    python3 scripts/ci/documentation.py
    python3 scripts/ci/former_name.py
    python3 scripts/privacy_check.py --range "$base..HEAD" --worktree
}

# Under the release build tags, from the shared build cache; server_test_env.py keeps the tests off the live profile.
gogate() {
    step=$1
    shift
    (cd server && python3 -I ../scripts/test/server_test_env.py -- go "$step" -tags "$tags" "$@")
}
tags=$(cat server/build-tags.txt)
plan=${2:-}
targets=./...
if [ -n "$plan" ]; then targets=$(cat "$plan/go"); fi
# The race and vet suites include test-only packages. Ask Go for build inputs under the exact release
# constraints, including the platform of each cross-build. The ./... pattern already omits test-only packages.
build_targets() (
    export CGO_ENABLED=0
    packages=$targets
    if [ -n "$plan" ]; then
        packages=$(gogate list -mod=readonly -f '{{if .GoFiles}}{{.ImportPath}}{{end}}' $targets)
    fi
    if [ -n "$packages" ]; then
        echo "tier0: go build $packages"
        gogate build ${plan:+-o /dev/null} $packages
    fi
)

build_and_vet() {
    if [ -n "$targets" ]; then
        build_targets
        echo "tier0: go vet $targets"
        gogate vet $targets
        if [ -n "$plan" ] && [ -f "$plan/platforms" ]; then
            for target in linux-amd64 linux-arm64 darwin-amd64 darwin-arm64; do
                GOOS=${target%-*} GOARCH=${target#*-} build_targets
            done
        fi
    fi
}

contracts() (
    # The contract tests hold the code to what other parts, other versions and models read of it. A change can break one far
    # from the packages it touches, which are all that tier1.sh tests, so they always run. These packages hold little else
    # (archguard: the layering rules) and run whole.
    whole="./internal/archguard ./internal/prompts ./internal/mcpserver"
    # Of the others run the tests that name a record or a size ceiling themselves, from their func line to the next: a new
    # one counts in any package. hub and assistant are always asked for theirs, so that losing them all is a failure.
    words='[Gg]olden|GOLDEN|WireSamples|ROUTE_SCOPES|spec(/|", ")fixtures|BytesBudget|AgyDeclareBytes|AllocsPerRun[(]'
    picked=$(cd server && find ./internal ./cmd -type f -name '*_test.go' -exec awk -v words="$words" -v whole=" $whole " '
            FNR == 1 || /^func / { test = "" }
            /^func Test/ { test = $2; sub(/[^A-Za-z0-9_].*/, "", test) }
            test && ($0 ~ words || test ~ /^(TestEveryTableIsNamedByCode|TestOneBuild)$/) {
                package = FILENAME; sub(/\/[^\/]*$/, "", package)
                if (!index(whole, " " package " ")) print package, test
                test = ""
            }' {} +)
    packages=$(printf '%s\n' ./internal/hub ./internal/assistant "$picked" | cut -d' ' -f1 | sort -u)
    tests=$(printf '%s\n' "$picked" | cut -d' ' -f2 | sort -u | paste -sd '|' -)

    # The suites need nothing of each other and run side by side, on the processors the release gate would take.
    go_p=$(python3 scripts/test/machine_limits.py go-p)
    export GO_TEST_P="$go_p" GOMAXPROCS="${GOMAXPROCS:-$go_p}"
    echo "tier0: layering and contract tests"
    logs=$(mktemp -d)
    trap 'rm -rf "$logs"' EXIT
    gogate test -count=1 $whole >"$logs/1" 2>&1 & suites=$!
    gogate test -count=1 -run "^($tests)\$" $packages >"$logs/2" 2>&1 & suites="$suites $!"
    python3 -I scripts/test/isolated.py python3 scripts/test/test_wire_schema.py >"$logs/3" 2>&1 & suites="$suites $!"
    broken=
    for suite in $suites; do wait "$suite" || broken=1; done
    # All that failed: the tests, then their package. One that ran no test has not passed, whatever its exit status.
    failed=$(sed -nE -e 's/^(--- FAIL|FAIL|ERROR): ([^ ]+).*/\2/p' \
        -e 's#^FAIL[[:space:]]+[^[:space:]]*/server/([^[:space:]]+).*#(\1)#p' \
        -e 's#^(ok|\?)[[:space:]]+[^[:space:]]*/server/([^[:space:]]+).*\[no test.*#(\2 ran no test)#p' \
        -e 's/^Ran 0 tests.*/(test_wire_schema.py ran no test)/p' "$logs"/*)
    if [ -n "$broken$failed" ]; then
        cat "$logs"/*
        echo "tier0: layering and contract tests failed:" $failed >&2
        exit 1
    fi
    echo "tier0: layering and contract tests passed: $(cat "$logs"/* | grep -c '^ok') packages, test_wire_schema.py"
)

web_types() {
    fork=$(python3 scripts/ci/fork_point.py "$base")
    if [ -x web/node_modules/.bin/tsc ]; then
        echo "tier0: web typecheck (tsc -b)"
        if ! (cd web && ./node_modules/.bin/tsc -b); then
            echo "tier0: web typecheck failed; after a dependency change, run npm ci --no-audit --no-fund in web/ first" >&2
            exit 1
        fi
        echo "tier0: web typecheck passed"
    elif { git diff --name-only --no-renames "$fork" --; git ls-files --others --exclude-standard; } |
        grep -qE '^(web|spec|schema)/'; then
        echo "tier0: web, spec or schema files changed but web/node_modules is missing, so they cannot be typechecked:" \
            "run npm ci --no-audit --no-fund in web/" >&2
        exit 1
    else
        echo "tier0: web typecheck skipped: no web/node_modules, and no change under web/, spec/ or schema/"
    fi
}

# A fast release already schedules its own lanes, including the web typecheck.
checks="policy build_and_vet contracts"
workers=0
if [ -z "$plan" ]; then
    checks="$checks web_types"
    workers=$(python3 scripts/test/machine_limits.py overlap-workers)
fi

jobs=
for check in $checks; do
    if [ "$workers" -gt 0 ]; then
        "$check" & jobs="$jobs $!"
    else
        "$check"
    fi
done
status=0
for job in $jobs; do wait "$job" || status=$?; done
exit "$status"
