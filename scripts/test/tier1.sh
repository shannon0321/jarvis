#!/bin/sh
# Tier 1 (60 to 90 s on the 64-core build machine): check-fast.sh, then the tests of what the branch and the working
# tree change (scripts/test/changed_scope.py): the unittests beside changed scripts, the web tests close to the changed
# web files (the whole suite when a file every test reads changed), and `go test` of the changed Go packages, with -race
# only on the concurrent ones (scripts/test/race_packages.py) outside the packages go_partitions splits.
# Usage: sh scripts/test/tier1.sh [base]; the base defaults to origin/main, else the local main, as in check-fast.sh.
# Vitest workers and go test -p are sized for the machine (machine_limits.py: 3 workers and -p 2 on a 16 GB Mac mini);
# GO_TEST_JOBS bounds the partitions that run at once (2 there). WEB_TEST_WORKERS and GO_TEST_P override. On such a machine more than 100 web test files, or the whole suite, are not
# run here: run this on the build machine, or set TIER1_WEB_LIMIT=0. It then exits 3 after the other tests.
set -eu
cd "$(dirname "$0")/../.."
base=${1:-}
scope() { python3 scripts/test/changed_scope.py "$1" ${base:+--base "$base"}; }

sh scripts/test/check-fast.sh ${base:+"$base"}

tests=$(scope scripts)
if [ -n "$tests" ]; then
  printf '%s\n' "$tests" | while read -r dir modules; do
    echo "tier1: scripts/$dir: $modules"
    (cd "scripts/$dir" && python3 -m unittest $modules)
  done
fi

web=$(scope web)
handover=$(scope web-handover)
if [ -n "$handover" ]; then
  echo "tier1: web tests NOT run here: $handover. Run tier1.sh on the build machine, or set TIER1_WEB_LIMIT=0." >&2
elif [ "$web" = "--all" ]; then
  echo "tier1: shared web configuration changed: the whole vitest suite"
  python3 scripts/test/web_shards.py
elif [ -n "$web" ]; then
  echo "tier1: vitest:" $(printf '%s\n' "$web" | grep -c .) "test file(s) close to the change"
  python3 scripts/test/web_shards.py $web
fi

race=$(scope go-race)
plain=$(scope go-plain)
go_p=$(python3 scripts/test/machine_limits.py go-p)
GO_TEST_JOBS=$(python3 scripts/test/machine_limits.py go-jobs)
export GO_TEST_JOBS
gotest() {
  (cd server && python3 -I ../scripts/test/server_test_env.py -- \
    python3 -I ../scripts/test/go_test_partitioned.py go test -count=1 -p "$go_p" -timeout 10m "$@")
}
if [ -n "$race" ]; then
  echo "tier1: go test -race" $race
  gotest -race $race
fi
if [ -n "$plain" ]; then
  echo "tier1: go test" $plain
  gotest $plain
fi
if [ -n "$handover" ]; then
  echo "tier1: the web tests are still to run: $handover" >&2
  exit 3
fi
