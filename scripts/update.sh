#!/bin/sh
# Update this installation from the checked-out source. Never publish Git refs.
set -eu
exec python3 -I "$(dirname "$0")/source.py" upgrade "$@"
