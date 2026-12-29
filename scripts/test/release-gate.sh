#!/bin/sh
# The release gate, run on the build machine before a release: tier0.sh's static gates, every Go package of the server
# module through go_test_partitioned.py, the whole vitest suite in parallel shards (web_shards.py) and every script
# unittest. -race runs on the concurrent packages of scripts/test/race_packages.py and not on the exempt ones; it runs on
# every package when the release changes production concurrency (changed_scope.py release-race).
# One gate runs at a time on a machine (gate_lock.py): a second one waits. Each suite runs even when an earlier one
# failed; the exit status is non-zero when any did. A pass on committed code is recorded by its tree (gate_record.sh),
# which pushing main and deploy.sh ask for. Uncommitted changes are tested all the same and never recorded.
# Usage: sh scripts/test/release-gate.sh [base]
# base is what the release is measured against, for the static gates and for the race decision: the last released
# commit (default: origin/main, else main, as tier0.sh). A pass against a base that is not on it is not recorded, because
# the static gates miss what lies before that base. GO_TEST_P, WEB_TEST_SHARDS and WEB_TEST_WORKERS override the sizes of
# machine_limits.py.
set -u
cd "$(dirname "$0")/../.."
if [ -z "${PERSONA_TEST_GATE_HELD:-}" ]; then
    exec python3 scripts/test/gate_lock.py -- sh scripts/test/release-gate.sh "$@"
fi

base=${1:-}
failed=
fail() { failed="$failed; $1"; echo "release-gate: $1 failed" >&2; }
timed() (
    name=$1
    shift
    echo "release-gate: starting $name"
    started=$(date +%s)
    "$@"
    status=$?
    echo "release-gate: $name took $(($(date +%s) - started)) s"
    exit "$status"
)
step() { timed "$@" || fail "$1"; }
go_p=$(python3 scripts/test/machine_limits.py go-p) || exit 2
GO_TEST_JOBS=$(python3 scripts/test/machine_limits.py go-jobs) || exit 2
trunk=$(git rev-parse --verify --quiet 'refs/remotes/origin/main^{commit}' || git rev-parse --verify 'refs/heads/main^{commit}')
unrecorded=
if [ -n "$base" ] && ! git merge-base --is-ancestor "$base" "$trunk"; then
    unrecorded="the base $base is not on the trunk, so a part of the change went unmeasured"
elif ! tree=$(sh scripts/test/gate_record.sh tree); then
    unrecorded="the checkout had uncommitted changes"
fi
[ -z "$unrecorded" ] || echo "release-gate: a pass will not be recorded: $unrecorded" >&2
echo "release-gate: tree=${tree:-unrecorded} base=${base:-$trunk}"
export GO_TEST_JOBS GO_TEST_P="$go_p" GOMAXPROCS="${GOMAXPROCS:-$go_p}"
gotest() {
  (cd server && python3 -I ../scripts/test/server_test_env.py -- \
    python3 -I ../scripts/test/go_test_partitioned.py go test -count=1 -timeout 30m "$@")
}

# Tier 0 runs contracts under the release tags. The full Go suite uses default
# tags and the race detector, so those are distinct checks. The Python wire
# suite is identical and has already run on a successful Tier 0.
go_suite() (
  failed=
  reason=$(python3 scripts/test/changed_scope.py release-race ${base:+--base "$base"}) ||
      reason="the release's diff could not be read"
  module=$(cd server && go list -m) && listed=$(cd server && go list ./...) && [ -n "$listed" ] || exit 1
  packages=$(printf '%s\n' "$listed" | sed "s#^$module#.#")
  if [ -n "$reason" ]; then
    echo "release-gate: -race on every package: $reason"
    step "go test -race (every package)" gotest -race $packages
  else
    echo "release-gate: -race on the concurrent packages: the release changes no production concurrency"
    race=$(cd server && python3 ../scripts/test/race_packages.py $packages) || exit 1
    plain=$(printf '%s\n' "$packages" | awk -v race="$race" 'BEGIN {
      n = split(race, names, "\n"); for (i = 1; i <= n; i++) seen[names[i]] = 1
    } !($0 in seen)') || exit 1
    if [ "$workers" -gt 0 ] && [ "$go_p" -gt 1 ] && [ -n "$plain" ] && [ -n "$race" ]; then
      # Share the package budget. Plain packages are short but add a tail after the last race test.
      plain_slots=$(( (go_p + 7) / 8 ))
      GO_TEST_P=$plain_slots timed "go test" gotest $plain & plain_pid=$!
      GO_TEST_P=$((go_p - plain_slots)) step "go test -race" gotest -race $race
      wait "$plain_pid" || fail "go test"
    else
      [ -z "$race" ] || step "go test -race" gotest -race $race
      [ -z "$plain" ] || step "go test" gotest $plain
    fi
  fi
  [ -z "$failed" ]
)

script_suite() (
  failed=
  for d in ci deploy diag mock test; do
    (
      cd "scripts/$d" || exit 1
      if [ "$d" = test ] && [ "$wire_passed" = yes ]; then
        set --
        for file in test_*.py; do
          [ "$file" = test_wire_schema.py ] || set -- "$@" "${file%.py}"
        done
        python3 -I ../test/isolated.py python3 -m unittest "$@"
      else
        python3 -I ../test/isolated.py python3 -m unittest discover -p 'test_*.py'
      fi
    ) || fail "scripts/$d unittests"
  done
  [ -z "$failed" ]
)

step "static gates" sh scripts/test/tier0.sh ${base:+"$base"}
wire_passed=no
[ -n "$failed" ] || wire_passed=yes

# A lane owns its exit status. Join every job before inspecting the checkout
# or recording success, including after a failure.
workers=$(python3 scripts/test/machine_limits.py overlap-workers) || exit 2
if [ "$workers" -gt 0 ]; then
  timed "vitest" python3 -I scripts/test/web_shards.py --workers "$workers" & web_pid=$!
  timed "script tests" script_suite & script_pid=$!
  step "Go" go_suite
  wait "$web_pid" || fail "vitest"
  wait "$script_pid" || fail "script tests"
else
  step "Go" go_suite
  step "vitest" python3 -I scripts/test/web_shards.py
  step "script tests" script_suite
fi

if [ -n "$failed" ]; then
  echo "release-gate: failed:${failed#;}" >&2
  exit 1
fi
if [ -z "$unrecorded" ] && [ "$(sh scripts/test/gate_record.sh tree)" != "$tree" ]; then
  unrecorded="the checkout changed while the gate ran"
fi
if [ -n "$unrecorded" ]; then
  echo "release-gate: passed, but not recorded: $unrecorded"
elif sh scripts/test/gate_record.sh write "$tree"; then
  echo "release-gate: passed, and recorded for the code of $(git rev-parse --short HEAD)"
else
  echo "release-gate: passed, but the record could not be written" >&2
  exit 1
fi
