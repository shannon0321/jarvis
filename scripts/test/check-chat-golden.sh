#!/bin/sh
# Shared behavioral gate for local checks and release staging.
set -eu
cd "$(dirname "$0")/../.."
(
    cd server
    python3 -I ../scripts/test/server_test_env.py -- go test -count=1 -run '^TestChatHistoryGolden$' ./internal/assistant
)
cd web
python3 -I ../scripts/test/isolated.py ./node_modules/.bin/vitest run --maxWorkers=1 src/views/chat/chat-history.golden.test.tsx
