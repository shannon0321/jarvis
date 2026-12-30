#!/bin/sh
# Tier 1 (60 to 90 s on the 64-core build machine): check-fast.sh, then the tests of what the branch and the working
# tree change (scripts/test/changed_scope.py): the unittests beside changed scripts, the web tests importing or explicitly covering changed
# web files (the whole suite when a file every test reads changed), and `go test` of the affected Go packages, with -race
# only on the concurrent ones (scripts/test/race_packages.py) outside go_partitions.LARGE.
# Usage: sh scripts/test/tier1.sh [base]; the base defaults to origin/main, else the local main, as in check-fast.sh.
# On a shared host, acquire a Go test slot before running focused tests with GOMAXPROCS=4 and go test -p 4.
# Run focused Vitest files with --maxWorkers=2. Coordinate one full-suite partitioned or sharded run at a time.
# Vitest workers are sized for the machine. The server runner defaults to two Go packages and one process per split
# package. WEB_TEST_WORKERS, GO_TEST_P and GO_TEST_JOBS override. On a 16 GB Mac mini more than 100 web test files, or the whole suite, are not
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
    (cd "scripts/$dir" && python3 -I ../test/isolated.py python3 -m unittest $modules)
  done
fi

web=$(scope web-graph)
handover=$(printf '%s' "$web" | python3 scripts/test/changed_scope.py web-handover --selection ${base:+--base "$base"})
if [ -n "$handover" ]; then
  echo "tier1: web tests NOT run here: $handover. Run tier1.sh on the build machine, or set TIER1_WEB_LIMIT=0." >&2
elif [ "$web" = "--all" ]; then
  echo "tier1: unbounded web scope: the whole vitest suite"
  python3 -I scripts/test/web_shards.py
elif [ -n "$web" ]; then
  echo "tier1: vitest:" $(printf '%s\n' "$web" | grep -c .) "test file(s) close to the change"
  set --
  while IFS= read -r file; do set -- "$@" "$file"; done <<EOF
$web
EOF
  python3 -I scripts/test/web_shards.py "$@"
fi

packages=$(scope go)
race=$(printf '%s\n' "$packages" | sed -n 's/^race //p')
plain=$(printf '%s\n' "$packages" | sed -n 's/^plain //p')
gotest() {
  (cd server && python3 -I ../scripts/test/server_test_env.py -- \
    python3 -I ../scripts/test/go_test_partitioned.py go test -count=1 -timeout 10m "$@")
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
