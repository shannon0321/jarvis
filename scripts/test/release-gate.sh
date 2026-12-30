#!/bin/sh
# The full gate runs on the build machine: tier0.sh's static gates, every Go package of the server
# module through go_test_partitioned.py, the whole vitest suite in parallel shards (web_shards.py) and every script
# unittest. -race runs on the concurrent packages of scripts/test/race_packages.py and not on the exempt ones; it runs on
# every package when the release changes production concurrency (changed_scope.py release-race).
# One gate runs at a time on a machine (gate_lock.py): a second one waits. Each suite runs even when an earlier one
# failed; the exit status is non-zero when any did. A pass on committed code is recorded by its tree (gate_record.sh),
# which pushing main and deploy.sh ask for. Uncommitted changes are tested all the same and never recorded.
# Usage: sh scripts/test/release-gate.sh [--mode full|fast] [--measure] [base]
# Fast runs the affected suites and queues the complete gate on the pinned commit. High risk runs full inline.
# base is what the release is measured against, for the static gates and for the race decision: the last released
# commit (default: origin/main, else main, as tier0.sh). A pass against a base that is not on it is not recorded, because
# the static gates miss what lies before that base. GO_TEST_P, WEB_TEST_SHARDS and WEB_TEST_WORKERS override the sizes of
# machine_limits.py.
set -u
cd "$(dirname "$0")/../.."
if [ -z "${PERSONA_TEST_GATE_HELD:-}" ]; then
    exec python3 scripts/test/gate_lock.py -- sh scripts/test/release-gate.sh "$@"
fi

mode=full
measure=no
case "${1:-}" in
    --mode) mode=${2:-}; shift 2 || exit 2 ;;
    --fast) mode=fast; shift ;;
esac
case "$mode" in fast|full) ;; *) echo "release-gate: expected fast or full" >&2; exit 2 ;; esac
expected=
if [ "${1:-}" = --expect ] && [ "$mode" = full ]; then
    expected=$2 expected_tree=$3
    shift 3
fi
if [ "${1:-}" = --measure ] && [ "$mode" = fast ]; then measure=yes; shift; fi
[ "$#" -le 1 ] || exit 2
case "${1:-}" in -*) exit 2 ;; esac
requested=${1:-}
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
trunk_ref=refs/remotes/origin/main
git rev-parse --verify --quiet "$trunk_ref^{commit}" >/dev/null || trunk_ref=refs/heads/main
commit=$(git rev-parse --verify HEAD) || exit 2
trunk=$(git rev-parse --verify "$trunk_ref^{commit}") || exit 2
base=$(git rev-parse --verify "${requested:-$trunk}^{commit}") || exit 2
pinned=$base
if [ "$mode" = fast ]; then
    if prior=$(git rev-parse --verify --quiet "refs/release-gate-fast/$base"); then base=$prior; fi
    if ! sh scripts/test/gate_record.sh check-failures "$commit"; then
        echo "release-gate: previous full gate failed, synchronous full required"
        [ "$measure" = no ] || exit 3
        mode=full
    fi
fi
unrecorded=
if ! git merge-base --is-ancestor "$base" "$trunk"; then
    unrecorded="the base $base is not on the trunk, so a part of the change went unmeasured"
elif ! tree=$(sh scripts/test/gate_record.sh tree); then
    unrecorded="the checkout had uncommitted changes"
fi
if [ -n "$expected" ]; then
    [ "$commit" = "$expected" ] && [ "${tree:-}" = "$expected_tree" ] || exit 1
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
  if [ -n "$expected" ]; then
    reason="complete verification after fast pass"
  fi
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

full_suite() {
  step "static gates" sh scripts/test/tier0.sh ${base:+"$base"}
  wire_passed=no
  [ -n "$failed" ] || wire_passed=yes

  # A lane owns its exit status. Join every job before inspecting the checkout
  # or recording success, including after a failure.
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
}

# A measured gate exercises the same lanes but cannot authorize publication or start a full run.
fast_web() (
    selection=$(python3 scripts/test/changed_scope.py web-graph --base "$base") || exit 1
    if [ -z "$selection" ] || [ "$selection" = --all ]; then
        touch "$plan/unbounded"
        exit $?
    fi
    echo "release-gate: selected $(printf '%s\n' "$selection" | wc -l) web files"
    set --
    while IFS= read -r file; do set -- "$@" "$file"; done <<EOF
$selection
EOF
    python3 -I scripts/test/web_shards.py --shards 1 ${workers:+--workers "$workers"} "$@"
)

fast_scripts() (
    failed=
    while read -r dir modules; do
        (cd "scripts/$dir" && python3 -I ../test/isolated.py python3 -m unittest $modules) ||
            fail "scripts/$dir unittests"
    done < "$plan/scripts"
    [ -z "$failed" ]
)

fast_types() (cd web && ./node_modules/.bin/tsc -b)
fast_bundle() (
    # build:release writes both web/dist and a cache in Git's common directory.
    # A clone shares the object database only. Neither path belongs to a publisher.
    git clone --quiet --shared --no-checkout . "$plan/source" &&
        git -C "$plan/source" checkout --quiet --detach "$commit" &&
        cd "$plan/source/web" && npm run build:release
)

fast_suite() {
    targets=$(cat "$plan/go") || exit 2
    if [ "$workers" -gt 0 ]; then
        # Share the Go slots with the release-tag contracts. One web shard leaves room for tsc and Vite.
        half=$(( (go_p + 1) / 2 ))
        GO_TEST_P=$half GOMAXPROCS=$half timed "static gates" sh scripts/test/tier0.sh "$base" "$plan" & static_pid=$!
        if [ -f "$plan/web" ]; then
            timed vitest fast_web & web_pid=$!
            timed typecheck fast_types & types_pid=$!
        fi
        if [ -f "$plan/bundle" ]; then timed bundle fast_bundle & bundle_pid=$!; fi
        if [ -s "$plan/scripts" ]; then timed scripts fast_scripts & script_pid=$!; fi
        if [ -n "$targets" ]; then GO_TEST_P=$half GOMAXPROCS=$half step "Go" gotest -race $targets; fi
        wait "$static_pid" || fail "static gates"
        if [ -f "$plan/web" ]; then
            wait "$web_pid" || fail vitest
            wait "$types_pid" || fail typecheck
        fi
        if [ -f "$plan/bundle" ]; then wait "$bundle_pid" || fail bundle; fi
        if [ -s "$plan/scripts" ]; then wait "$script_pid" || fail scripts; fi
    else
        workers=
        step "static gates" sh scripts/test/tier0.sh "$base" "$plan"
        [ -z "$targets" ] || step "Go" gotest -race $targets
        if [ -f "$plan/web" ]; then step typecheck fast_types; step vitest fast_web; fi
        [ ! -f "$plan/bundle" ] || step bundle fast_bundle
        [ ! -s "$plan/scripts" ] || step scripts fast_scripts
    fi
}

workers=$(python3 scripts/test/machine_limits.py overlap-workers) || exit 2
if [ "$mode" = fast ]; then
    [ -z "$unrecorded" ] && git merge-base --is-ancestor "$base" "$commit" || exit 2
    plan=$(mktemp -d) || exit 2
    trap 'rm -rf "$plan"' EXIT
    reason=$(python3 scripts/test/changed_scope.py fast-plan --base "$base" --plan "$plan") || exit 2
    if [ -n "$reason" ]; then
        echo "release-gate: synchronous full required: $reason"
        [ "$measure" = no ] || exit 3
        mode=full
    fi
fi
if [ "$mode" = fast ]; then
    fast_suite
    if [ -f "$plan/unbounded" ] && [ -z "$failed" ]; then
        echo "release-gate: synchronous full required: unresolved web selection"
        [ "$measure" = no ] || exit 3
        mode=full
    fi
fi
if [ "$mode" = full ]; then full_suite; fi

if [ -n "$failed" ]; then
  if [ "$mode" = full ] && [ -z "$expected$unrecorded" ]; then
    sh scripts/test/gate_record.sh fail "$commit" || exit 2
  fi
  echo "release-gate: failed:${failed#;}" >&2
  exit 1
fi
if [ -z "$unrecorded" ] && { [ "$(sh scripts/test/gate_record.sh tree)" != "$tree" ] ||
    [ "$(git rev-parse HEAD)" != "$commit" ] ||
    { [ "$mode" = fast ] && [ "$(git rev-parse "$trunk_ref")" != "$trunk" ]; } ||
    [ "$(git rev-parse "${requested:-$trunk_ref}^{commit}")" != "$pinned" ]; }; then
  unrecorded="the checkout changed while the gate ran"
fi
if [ -n "$unrecorded" ]; then
  echo "release-gate: passed, but not recorded: $unrecorded"
  [ "$mode" = full ] && [ -z "$expected" ] || exit 1
elif [ "$measure" = yes ]; then
  echo "release-gate: fast measurement passed, no record"
elif [ "$mode" = fast ]; then
  sh scripts/test/gate_record.sh queue "$commit" "$base" || exit 1
elif sh scripts/test/gate_record.sh write "$tree" "$commit"; then
  echo "release-gate: passed, and recorded for the code of $(git rev-parse --short HEAD)"
else
  echo "release-gate: passed, but the record could not be written" >&2
  exit 1
fi
