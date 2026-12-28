# Local tools

Run these from the repository root unless a command says otherwise.

| Tool | Purpose |
| --- | --- |
| `scripts/deploy/deploy.sh [machine id, web or rollback]` | Release a commit that passed the release gate: make it `main` on `origin` and here, put it live on the hub and the configured machines, and check it; or put the build before back |
| `scripts/test/check-fast.sh [integration base]` | Mandatory fast gate for every change and every commit: Go formatting, package sizes, CLI channels, English prompt templates, privacy of the diff, server build and vet, layering test, contract tests (wire samples and schemas, prompt and tool goldens, tool size ceilings), web typecheck, and the chat history golden when the diff touches it |
| `scripts/test/tier0.sh`, `tier1.sh` | Tiered checks: static and compile gates with the layering and contract tests, changed-scope tests (`changed_scope.py`, `-race` only where `race_packages.py` finds concurrency) |
| `scripts/test/server_test_env.py` | Isolate server tests from the live profile (default entry for changed-scope targeted `go test -run`) |
| `scripts/test/go_test_partitioned.py` | Split large Go packages into bounded partitions (`-p 16`); use only for explicit whole-package or broad/full regression runs, not routine changed-scope checks |
| `scripts/test/release-gate.sh [last release]` | The gate a release passes on the build machine: static gates, every Go package (`-race` on the concurrent ones; on all when the release changes concurrency), the web suite in shards, script tests; one at a time. A pass on committed code is recorded by its tree (`gate_record.sh`) |
| `scripts/test/web_shards.py`, `gate_lock.py`, `machine_limits.py` | Run vitest as parallel shards; run one gate at a time on a machine; size vitest workers and `go test -p` for it |
| `scripts/mock/mock_hub.py` | Serve synthetic hub data for the web app and browser tests |
| `scripts/gen/` | Regenerate SDKs, wire types and the Deno adapter from their sources |
| `scripts/privacy_check.py` and `scripts/hooks/` | Scan the worktree, staged changes, commits and push ranges for private values; `pre-commit` also runs the fast gate |
| `scripts/test/backup_restore_drill.py` | Verify a backup on an isolated test target |

Testing is described in `AGENTS/09-testing.md` and deployment in `AGENTS/10-deployment.md`; configuration in `AGENTS/operations/config.md`.
