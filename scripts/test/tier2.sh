#!/bin/sh
# Tier 2 (nightly, the whole repository, on the build machine): release-gate.sh with -race on every package of the
# server module, where a release races only the concurrent ones. It takes the same one-gate-at-a-time lock. Schedule it
# on the trunk, for example from cron: cd <checkout> && git pull --ff-only && sh scripts/test/tier2.sh
# Usage: sh scripts/test/tier2.sh [base for the static gates, as tier0.sh]
exec sh "$(dirname "$0")/release-gate.sh" --full-race "$@"
