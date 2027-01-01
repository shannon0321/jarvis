# Testing

> Where and how tests run, how to write one, and how to read a red run. Read this before you run anything, add a
> test, or report that something passes. See project principle 4 and engineering constraint 10 of `AGENTS.md`.

---

## Chat history golden checks

`sh scripts/test/check-fast.sh` runs `scripts/test/check-chat-golden.sh` when the branch or the working tree changes
`server/internal/assistant`, `server/internal/transcript`, `web/src/views/chat`, `spec/fixtures/chat-history` or the
script, measured from the integration base. The release gate runs its tests with the whole suites.
Install the pinned Web dependencies with `npm ci --no-audit --no-fund` in `web/` first.
The fixture in `spec/fixtures/chat-history/` describes an invented conversation. The Go test projects
three segments through SQLite and RPC, checks every backward page, and exercises receipt lookalikes,
stale exchange hints and long unbroken UTF-8 output. The Web test uses the real store, transcript and
renderer with a synthetic Hub. It verifies the pinned prefix, the upload thumbnail and each replacement
socket's subscription. Keep the test data portable and independent of any machine or account.

## Where tests run

Builds, type checks, tests and headless browsers run in a checkout of your branch, on a **Linux build machine** when
you have one. On a small computer (8 GiB, say) run one at a time, with `GOMAXPROCS=2`, `go test -p=1` and vitest's
`--maxWorkers=1`. Server tests need Go 1.27 and the embedded runtime packages. Extension source fixtures and the full suite also need Bun and Node on PATH.
Tests that need the store create a private temporary SQLite file.

## Empirical spikes and outcome measurements

Evidence tier 1 is a reproducible run of the exact version or inspection of the installed code. Tier 2 is the
official documentation or source for that version. Use tier 3 (third-party reports and memory) only for leads.
Test disputed behaviour directly.

Before the first run, fix the hypothesis, baseline, simpler alternative, pass/fail criteria, guardrails and time
limit. Run the smallest comparison in a temporary directory or worktree. Record failures too. Clean up what you created.

Measure the outcome and each guardrail (what must not regress) before and after the change. Use the same inputs,
load, environment and statistic. Report both values against the target. Mark missing measurements `UNMEASURED`
and say why. Never lower a threshold, weaken a test or narrow the dataset to turn a failure into a pass.

## Changed-scope testing first

Apply [Single-Pass Test Ownership](design/agent-harness.md#single-pass-test-ownership) across the checks below.
The scope tables describe coverage across the worker, commit hook and release gate. Each role runs only its
share. Count checks already performed by the hook or gate once.

| Change scope | Mandatory verification | Do not run |
| --- | --- | --- |
| Docs-only (Markdown or comments with no behaviour, schema or fixture change) | `sh scripts/test/check-fast.sh` (includes `privacy_check.py`) | Go test suites, web tests/builds, unrelated script tests |
| Routine Go change or fix | `sh scripts/test/check-fast.sh`, affected `go build` / `go vet` (plus cross-platform checks when `node`/`link` or platform files change), and targeted `go test -count=1` (with `-race` and `-run '<TargetedRegex>'`) on only the changed packages and directly affected callers/guards | Untouched Go packages, whole `./...`, multi-directory `-race` runs (`./internal/hub/...`, `./internal/node/...`, `./internal/assistant/...`), web tests/builds, unrelated script suites |
| Web change (or shared `spec/`/`schema/` wire contract change) | `sh scripts/test/check-fast.sh`, `npx tsc -b`, `npm run check:architecture`, targeted `npx vitest run <affected-files>`, and `npm run build` (plus targeted Go wire/contract tests if shared contracts changed) | Unrelated Go suites or the full `npx vitest run` suite unless shared frontend infrastructure changed |
| Script, schema or generator change | `sh scripts/test/check-fast.sh` and only the matching `python3 -I ../test/isolated.py python3 -m unittest test_<name>` modules (plus `python3 scripts/gen/extension_schema.py --check` when `schema/` changed) | Unrelated Go, web or script suites |

**When broad or full-suite regression is allowed:** expand to multi-package or whole-module (`./...`) / full `vitest`
runs only when (1) shared wire/protocol contracts, core shared infrastructure/interfaces, or repo-wide refactors affect
callers across the codebase (or non-trivial merge conflict resolution spans packages), (2) the Go/Node toolchain or core
shared dependencies (`go.mod`, core `package-lock.json` packages) are upgraded, or (3) the owner explicitly requests a
full regression run. Every release gets full verification, synchronously or behind its fast pass as described below.

**Keep `-race` targeted:** pair `-race` with `-run '<TargetedRegex>'` on specific changed packages. Never run `-race`
across whole big packages (`assistant`, `node`, `hub`, `devices`, `extmgr`, `voice`), multiple large subtrees, or
`./...` by hand unless explicitly debugging a cross-package data race: the release gate does that (below).

## The commands

| Tier | From the root | Budget | Runs |
| --- | --- | --- | --- |
| 0 | `sh scripts/test/tier0.sh [base]` | about 30 s with warm build caches | The gates `check-fast.sh` runs first, against the base (`origin/main`, else `main`; what a merge in progress brings in from it is not your change, except to the privacy scan): the static checks, `go build` and `go vet` of the server module, `internal/archguard`, the contract tests (below), and `tsc -b` of the web app (needs `web/node_modules` when `web/`, `spec/` or `schema/` changed); no other tests |
| 1 | `sh scripts/test/tier1.sh [base]` | 60–90 s on the 64-core build machine | `check-fast.sh`, then what `changed_scope.py` finds in the diff and the working tree: the unittests beside changed scripts, the union of Vitest and explicit web selections, `go test` of affected packages; `-race` only on concurrent ones outside `go_partitions.LARGE` |

In a downstream fork whose `origin/main` predates a sync, use the fetched tip that was merged as the base for
local checks, for example `sh scripts/test/check-fast.sh upstream/main` or
`python3 scripts/ci/root_package_growth.py --base upstream/main`. The fork point includes an in-progress merge.
The guard still rejects growth added by the fork. Hooks and release records keep their normal trunk checks.

`python3 scripts/test/race_packages.py [--exempt | -v]` decides which packages are concurrent: a package is raced when
its code or tests, under any build tag, have a go statement, a channel, a parallel test, a `WaitGroup.Go` call, a `sync/atomic`, `os/signal` or
`golang.org/x/sync` import, an `AfterFunc`, or a test server or listener. The others (pure data, static checks) give
the detector nothing to compare; the counts go to stderr.

### The contract tests

A contract is what another part, another version or a model reads of the code: a wire sample, a prompt or tool golden,
a ceiling on the size of a prompt or a tool list, a wire schema. A change can break one far from the packages it
touches, where Tier 1 does not look, so Tier 0 tests them on every change. The last line of a failing run names all
that broke.

| Where | What Tier 0 runs |
| --- | --- |
| `internal/prompts`, `internal/mcpserver` | Every test |
| Any other package under `internal/` or `cmd/` (`internal/hub` and `internal/assistant` always included) | Each test that mentions a golden, `WireSamples`, `ROUTE_SCOPES`, `spec/fixtures`, a `...BytesBudget`, `AgyDeclareBytes` or an `AllocsPerRun` call. A new one is found by these words, so there is no list to add it to; any suite that runs no test fails the gate |
| `scripts/test/test_wire_schema.py` | Every test |

Run allocation limits without race instrumentation in Tier 0. Reject relying on the race run alone because
instrumentation changes allocation counts and some tests suppress those thresholds under `-race`.

This adds about 5 s with warm caches. The first run after an edit that `hub` or `assistant` compiles in also rebuilds
their test binaries: allow it two minutes more. A targeted `go test` of them without `-race` has already built them.

### The release gate and machine sizes

**Rule.** Run `sh scripts/test/release-gate.sh --mode fast [base]` once on the clean publisher commit.
Use the last accepted ancestor as base. Fast includes any unverified interval from a pending predecessor.
It keeps static policy, privacy, architecture, release-tag contracts and affected build, vet, type and bundle
checks. The goal for bounded changes is under 60 seconds. Report queue and execution separately.
`--mode fast --measure` records nothing and exits 3 if the change needs full verification.
Guides select nothing, except `AGENTS/fixtures` and `AGENTS/sdk`, which a test and the SDK bundle read.

Tier 1 and the publisher use the Go production import graph in reverse at both endpoints, with default and
race build settings. Test-only edges stop at the importing suite. The publisher races every affected package,
including large ones. Combine the explicit web tests with Vitest's changed-file graph and run their union
once through `web_shards.py`. Run the selected scripts through `isolated.py`.

**Reject** fast publication for shared protocol, database or migration, Hub core, lifecycle, gate or hook,
toolchain or dependency changes, unresolved scope or any `changed_scope.py release-race` escalation.
The gate switches these to synchronous full verification. A production concurrency change includes a Go
statement, channel operation, synchronization or lock call. Test concurrency stays in its own binary.

**Full** is the default when the mode is omitted. It runs Tier 0, the server module, all web shards and all
script suites. Keep release-tag contracts distinct from default-tag tests. Tier 0 owns the Python wire suite
unless it fails. Full races concurrent packages and all packages on a production concurrency or dependency
change. The background full gate after fast acceptance races every package.

**Records.** `scripts/test/gate_record.sh` binds the full pass to `refs/release-gate/<tree>`. A fast pass
starts a temporary detached worktree at the exact commit. Keep its checkout outside Git metadata.
Reject a checkout under `.git` because Vite denies loading modules there. The worker tests in
`scripts/test/test_gate_record.py` verify placement and cleanup.

The provisional `refs/release-gate-fast/<commit>` pins the tested base and is usable only for that
commit while the worker holds its log lock. The worker checks the
expected commit and tree again before recording a verdict. Inspect `release-gate-jobs/<commit>.log` in
the common Git directory. A failed full gate invalidates the prior pass and records `refs/release-gate-failed/<tree>`.
Use `sh scripts/test/gate_record.sh check-failures <commit>` before switching to a candidate. It vetoes
unresolved failures in its history without requiring local evidence on consumers. A later full pass on a
correction clears the failure only on the corrected lineage. Reject a measurement, dirty tree or moved input
as authority to push.

| Subject | Rule |
| --- | --- |
| Tier 1 web tests | Those importing a changed module, those of the same name, those naming a changed file or locale key, the whole suite of a changed state machine (sync, outbox, store, feed, transcript) and 8 guard files; not all that `vitest related` reaches, so a release still runs everything. A laptop-class machine leaves more than 100 files, or the whole suite, to the build machine (`tier1.sh` exits 3; `TIER1_WEB_LIMIT=0` runs them) |
| One gate at a time | `gate_lock.py` holds a per-user lock while a gate runs; a second gate waits (`--no-wait` exits 75). The outer lock reports monotonic wait and execution times separately, with the exit status. Wrap a hand-run gate the same way: `python3 scripts/test/gate_lock.py -- <command>` |
| Release lanes | After Tier 0, `machine_limits.py overlap-workers` budgets parallel Go, Web and script suites. It reserves one script worker and up to one extra CPU per Go package slot for split tests. Reject reserving every short-lived partition for the whole run, which starves Web workers as the partition count grows. On overlap, plain packages share the Go budget with race tests, taking one slot per eight. Zero Web workers means serial suites, including on small machines. Every lane must finish successfully before recording a pass. |
| Web shards | `web_shards.py` runs the suite as parallel vitest processes and prints the totals of all shards, with the failed and skipped tests: 3 shards x 16 workers on the 64-core build machine when running Web alone, 1 x 3 on a 16 GB Mac |
| Machine sizes | `machine_limits.py` gives the shards, the workers, `go test -p` (2 on a 16 GB Mac, 16 elsewhere) and how many processes of a split package run at once (2 there, else all); `WEB_TEST_SHARDS`, `WEB_TEST_WORKERS`, `GO_TEST_P` and `GO_TEST_JOBS` override |

```bash
# --- mandatory fast gate (from the root, every change) ---
sh scripts/test/check-fast.sh                        # static checks, server build/vet/archguard, contract tests, web typecheck; the pre-commit hook runs it
sh scripts/test/tier1.sh                             # the same gate plus the tests of the diff (tier table above)

# --- server: default changed-scope build, vet and targeted tests (in server/) ---
export GOFLAGS=-trimpath
CGO_ENABLED=0 go build -tags "$(cat build-tags.txt)" ./... && go vet -tags "$(cat build-tags.txt)" ./...
gofmt -l internal cmd                                # must print nothing

# Targeted changed-scope tests (seconds; add -race for concurrency/state paths):
python3 -I ../scripts/test/server_test_env.py -- \
  go test -race -count=1 ./internal/assistant -run '^(TestA|TestB)$'

# --- web: only when web/ or shared spec/schema contracts changed (in web/) ---
npx tsc -b && npm run check:architecture && npx vitest run src/views/<affected-files> && npm run build

# --- scripts: only when scripts/ or covered schemas/configs changed (from the root) ---
(cd scripts/test && python3 -I ../test/isolated.py python3 -m unittest test_<name>)

# --- broad/full regression ONLY (shared core/protocol changes, toolchain/dep upgrades, or owner request) ---
sh scripts/test/release-gate.sh                      # from the root: all of the below, -race on concurrent packages
# in server/:
GOMAXPROCS=24 python3 -I ../scripts/test/server_test_env.py -- \
  python3 -I ../scripts/test/go_test_partitioned.py go test -count=1 -p 16 -timeout 30m ./...
# from the root:
python3 -I scripts/test/web_shards.py
for d in ci deploy diag mock test; do (cd scripts/$d && python3 -I ../test/isolated.py python3 -m unittest discover -p 'test_*.py') || break; done
```

| Rule | Why |
| --- | --- |
| Always through `server_test_env.py` | It isolates the run from the live profile |
| Scope tests to the diff (`check-fast.sh` + targeted `-run` / `-race`); run `./...` only when triggered above | Avoids wasting minutes testing untouched packages |
| Keep `-race` scoped to targeted `-run` tests on changed packages | Running `-race` across whole big packages (`assistant`, `node`, `hub`, `devices`, `extmgr`, `voice`) or `./...` is slow and unnecessary for routine checks |
| A whole split package (`assistant`, `assistant/rooms`, `node`, `hub`, `devices`, `extmgr`, `voice`, and `db` under `-race`) only through `go_test_partitioned.py` | Their thousands of tests run one after another inside a process; the runner has go build and link as always (`go test -exec`) and shares each of these binaries' tests out among several processes. It takes every `go test` flag, and `-timeout` is the package's. A plain `go test ./...` waits almost two minutes for `assistant` alone |
| `-p 16` for an explicit whole-module run | With `-p 1` the 180 small packages run one at a time |
| Prioritize long packages that finish near the end of the race run in [`go_partitions.LONGEST`](../scripts/test/go_partitions.py) | Go starts test binaries in argument order. Reject changing partitions or race coverage to move a package earlier. |
| `-count=1` | The test cache does not see inputs outside `server/` (fixtures, schemas, templates) |
| Several runs at once are fine | Every storage fixture has its own temporary path |
| A new `dbtest.Path` file opens as a byte copy of its migration set, migrated once per test process | `db.Open` then only checks the recorded migrations; `dbtest` sets `PERSONA_DBTEST_TEMPLATE` for this, never set it elsewhere |
| Under `timeout`, exit 124 is a timeout; any other non-zero exit is a failure even when every partition printed `ok` lines | Read the exit status, not only the tail |
| `CGO_ENABLED=0` | Tier 0 sets this only for its production build to match deployment. Vet and tests keep their host environment, including CGO for the race detector |
| `GOFLAGS=-trimpath` | All checkouts share one build cache. A test therefore finds repository files from its working directory (the package directory), never through `runtime.Caller` |

The Go launcher, `isolated.py` for script tests and `web_shards.py` for Vitest set up private homes, UTC and the C
locale. They exclude host Git, SSH, CLI and proxy settings. Tests set any such inputs inside their own fixtures.
Use the system Bash on macOS or put Bash 3.2 first on PATH to check deployment fixtures on Linux.

Web tests are in `07`. Script tests are Python `unittest` files beside the scripts
(`cd scripts/test && python3 -I ../test/isolated.py python3 -m unittest test_<name>`). A test that needs a git checkout (the privacy check, the SDK
bundle, the generated-copy guard) skips in a copy without one.

Before every commit, run the standalone repository privacy scan and the fast gate as part of the
[pre-commit self-check](12-version-and-policies.md#pre-commit-self-check). The fast gate's own privacy scan reads
only what the branch and the working tree change on top of the integration base (`origin/main`, else local `main`),
and all that a merge in progress brings in.

## What a test may do

Every test in the three suites is a fixed unit test: it calls the code in its own process with fakes for what that
code talks to, and it finishes in milliseconds. Scenarios that need real processes, a real browser or real waiting
are the scripted browser smoke checks in `web/e2e/`, run only when asked for.

| A test may | A test may not |
| --- | --- |
| Call the code in process, with the package's fakes or small fakes of its own | Start a child process: git, tmux, herdr, node, bun, a shell, the test binary again |
| Use its own SQLite file through `dbtest.Path(t)` | Listen on a socket or reach the network, but for `httptest` |
| Use the injected fake clock, or a short package timeout restored in `t.Cleanup` | Wait on real time: a sleep, a poll with a real interval, a product timeout left at its length |
| Read fixtures, goldens and the source tree | Drive a browser, soak, hunt races, or loop hundreds of random seeds |

| Kind | Budget on the build machine, in a whole run | Over it |
| --- | --- | --- |
| Go test | well under 0.3 s | Make it instant with a knob the test already has (a shorter timeout the code takes, the fake clock, a smaller fixture, fewer seeds), or delete it with what only it used |
| Web test | under 0.25 s, and a file under 3 s | The same |
| Script test | under 0.5 s | The same |

Guards that read the whole source tree, migration tests, the contract fixtures shared with the web app and goldens may
take a second or two; nothing else may. A test that fails one run in ten, or only beside certain neighbours, is
deleted or fixed, never kept as a known failure.

## Reading a red run

1. Search the output for `--- FAIL` and `panic:`; a panic in one partition hides the results of its other tests.
2. Before you blame your change, run the failing test alone and on the untouched trunk. The suites are kept green on
   the build machine, so a failure there is one to explain.
3. A test that fails one run in ten under load and passes alone is a timing fault in the test. Say so in your
   report; do not "fix" it with a longer sleep: make it a fixed unit test or delete it.
4. A golden, a baseline or a fixture that changed means behaviour changed. Regenerate it only when that change is
   what you intended, and say which files moved.

You report results as they are: which commands ran, their last lines, what failed and why you believe it is or is
not yours. "Should pass" is not a result.

## Writing a test

| Topic | Convention |
| --- | --- |
| Name | A sentence about behaviour: `TestASnapshotCannotClaimAnotherManagersSession`, not `TestClaim2` |
| Place | `x_test.go` beside `x.go`, more scenario files as `x_<scenario>_test.go` |
| Database | `dbtest.Path(t)` for each test; reuse the path when testing a reopen. `dbtest.Main(m)` gives subprocess helpers a common private path |
| The machine underneath | `testhome.Main` in the package's `TestMain` gives an empty `HOME`, a temporary root with no symlink in its path and none of the host's session, service or proxy variables, so a bare `go test` sees what the wrapper gives. It fails the run if a test creates `~/.persona` |
| A Unix socket's directory | `testhome.ShortDir(t)`: a socket's path holds 104 bytes on macOS, less than `t.TempDir()` with a test's name. Never `/tmp` by name: it is a link on macOS |
| Time | In a domain package: the injected fake clock, no `time.Sleep`. In an old root: a short package timeout restored in `t.Cleanup`, or a channel; never a sleep to "let it settle" |
| Parallelism | A domain package's tests call `t.Parallel()` and pass `-count=3 -shuffle=on`. Tests that use `t.Setenv` or swap a package variable cannot be parallel |
| Fakes | The assistant's `fakeHub` and `newTestService` in `assistant/fake_test.go`; a domain package builds its own small fakes for the interfaces it declares |
| Goldens | `golden(t, name, got)`; regenerate with `UPDATE_GOLDEN=1`, never by hand, with placeholder data only |
| Live tests | Tests that need a real model, terminal or device read an environment variable (`PERSONA_LIVE_...`) and skip without it. Do not add one for something a fake can show |
| Environment | A test that calls an entry point which sets a process variable sets that variable with `t.Setenv` first, so it is restored |
| Test data | Invented names and `example.com` only; never a real conversation, machine or account. `scripts/mock/mock_hub.py` serves made-up hub data and `scripts/mock/mock_model.py` a made-up model endpoint |

What a test is for: behaviour that still exists. When you remove a feature you remove its tests, fixtures, goldens
and mock data with it. You do not keep a test of something that is gone, and you do not delete a failing test of
something that is still there.

## Documentation checks

The fast gate checks that tracked Markdown references are reachable from `AGENTS.md` and that their local
links resolve. Model templates and built-in Skill packages stay with their runtime consumers. Run
`python3 -I scripts/test/isolated.py python3 -m unittest discover -s scripts/ci -p test_documentation.py` when editing this guard.

## Guards and what "shrink-only" means

Some tests read the source tree instead of running code: the layering rules (`02`), the text catalogs (`08`), the
English-only prompts (`05`), route scopes and wire samples (`06`). Their lists and baselines are
**shrink-only**: you never add a line to make a test pass. Either the code is wrong, or the record is regenerated
with the switch the failure names and its diff reviewed.

| Record | Regenerate with |
| --- | --- |
| Prompt and tool goldens | `UPDATE_GOLDEN=1 go test ./internal/<package> -run Golden` |
| Domain import exceptions (package sizes have no baseline) | `UPDATE_GOLDEN=1 go test ./internal/archguard -run '^TestPackageRules$'` |
| Route scopes | `PERSONA_UPDATE_ROUTE_SCOPES=1 go test ./internal/hub -run TestRouteScopes` |
| Wire samples | `go test -count=1 ./internal/hub -run '^TestWireSamples$' -update` |
| Hard-coded text counts | `UPDATE_I18N_BASELINE=1 go test ./internal/i18n -run Hardcoded` (only ever lower) |
| Build tags file | `go run ./internal/buildtags/printtags > build-tags.txt` after a dependency bump |

## What must stay green before you hand over

- **Every change**: `sh scripts/test/check-fast.sh` (including `gofmt` and `privacy_check.py`). For docs-only edits,
  this is sufficient — do not run unrelated Go or web test suites.
- **Server changes**: `go build`, `go vet`, and targeted tests (`-count=1` with `-run` and `-race` where relevant,
  through `server_test_env.py`) covering the touched packages and any affected guards. When `server/internal/node` or
  `server/internal/link` changes, also run `GOOS=windows GOARCH=amd64 go vet ./internal/node/... ./internal/link/...`
  and `GOOS=darwin GOARCH=arm64 go build ./...`.
- **Web changes (or shared `spec/`/`schema/` wire changes)**: `npx tsc -b`, `npm run check:architecture`, targeted
  `vitest` files, and `npm run build`. Skip web checks when `web/` and shared wire/spec files are untouched.
- **Script or schema changes**: the affected `scripts/*/test_*.py` modules (and `scripts/gen/extension_schema.py --check`
  when `schema/` changed).
- **A release** runs `sh scripts/test/release-gate.sh --mode fast` on the commit that goes out. `AGENTS/10-deployment.md` has
  the rest.
- **Broad or full regression**: only when shared core protocols/interfaces, toolchain/core dependencies, or cross-package
  conflict resolution justify it, or when the owner explicitly asks for it.
