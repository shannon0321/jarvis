# Persona — project principles and working rules

## Project principles (all work)

1. **Fix the root cause** with the simplest sound design, even when it takes a larger change.
   Remove dead paths, duplicate mechanisms, redundant checks and speculative fallbacks.
2. **Give each fact, state and decision one explicit owner.** Use that source downstream without guessing
   or keeping a second version.
3. **Separate principles from procedures, transport from domain logic and control from individual tools.**
   Extend contracts additively so different versions can work together.
4. **[Test unknowns in isolation](AGENTS/09-testing.md#empirical-spikes-and-outcome-measurements)** against a
   measured baseline and a simpler alternative before building (research approval excludes implementation).
   Report matched before/after numbers and guardrails or `UNMEASURED`, never lowering the bar after failure.
5. **[Write `Rule + Reject`](AGENTS/12-version-and-policies.md#falsifiable-design-rules)** with code or review
   evidence and update the owning guide when owner overrides reveal a pattern. Require explicit authorization
   for disruptive lifecycle changes, releases and irreversible actions.
6. **Keep work running through upgrades.** Leave no temporary clutter and keep the repository and commit
   messages free of personal or company ties.

## Rules by work scenario

Apply all six principles, including when supervising work. Follow each row that fits the task.
For any repository change, use the [workflow](AGENTS/12-version-and-policies.md) and [checks](AGENTS/09-testing.md).

| Work | Start here |
| --- | --- |
| Design, research or audit | [Evidence and measurements](AGENTS/09-testing.md#empirical-spikes-and-outcome-measurements) and [design rules](AGENTS/12-version-and-policies.md#falsifiable-design-rules) |
| Architecture or protocol | [Boundaries](AGENTS/02-server-architecture.md), [contracts](AGENTS/06-wire-contracts-and-extensions.md) and [lifecycle](AGENTS/13-lifecycle.md) |
| Agent harness, tools or collaboration | [Supervision](AGENTS/design/agent-harness.md), [tool and prompt design](AGENTS/05-prompts-and-agent-tools.md#minimal-tool-schemas) and [harness policy](AGENTS/12-version-and-policies.md#harness-design-and-retirement) |
| Coding or testing | [Engineering constraints](#engineering--coding-constraints), [guides by change](#index-of-the-detailed-rules) and [testing](AGENTS/09-testing.md) |
| Release or operations | [Release policy](AGENTS/12-version-and-policies.md), [deployment](AGENTS/10-deployment.md) and [lifecycle](AGENTS/13-lifecycle.md) |
| Docs or rules | [Documentation ownership](#documentation-ownership), [design rules](AGENTS/12-version-and-policies.md#falsifiable-design-rules) and [checks](AGENTS/09-testing.md#documentation-checks) |

---

## Engineering & coding constraints

### The project

**Persona** is a self-hosted agent product, each installation serving one owner: a hub on a server, a node on each of
the owner's computers that runs coding agents, an assistant that plans and supervises their work, and a web app as the
only client. This repository, `github.com/shannon0321/jarvis`, is its open-source home. It began as a fork of an
open-source project (`NOTICE`) and no longer follows it or takes anything from it. It is developed with coding agents;
there is no hosted CI, release channel or native client.

| Layer | Technology |
| --- | --- |
| Server | Go 1.27, one module in `server/`: programs in `server/cmd/`, 140 packages in `server/internal/` |
| Storage | Pure-Go SQLite in WAL mode, separate Hub and Manager files with hand-written SQL and embedded migrations |
| Web app | React 19, TypeScript 5.9 strict, Vite 7, Tailwind 4, vitest 4; own router and store |
| Agent CLIs | Claude Code (Stream-JSON), Codex and compatible CLIs (App-Server), Antigravity (ACP), driven by Go adapters in `server/internal/node/harness` |
| Extensions | `sdk/go` (separate Go module), `sdk/ts`, JSON Schemas in `schema/` |
| Tooling | Python 3 scripts in `scripts/`: test runner, deploy, generators, mock hub, privacy scan |

Processes: `web app ⇄ hub ⇄ manager (assistant, devices, extmgr) ⇄ node on each computer ⇄ agents`. Hub, manager
and nodes are replaced at different moments, so parts of different versions always talk to each other.

### 1. The hub is only a communication center

**You must not put product logic, a product table, a model call or an import of a manager into
`server/internal/hub`.** The hub authenticates, routes, relays and serves files. Whatever knows about tasks,
to-dos, the inbox, agents or extensions belongs to a manager (`assistant`, `devices`, `extmgr`). A manager's routes
are relayed from its route list automatically, so a new product route never touches the hub.

Details → [AGENTS/02-server-architecture.md](AGENTS/02-server-architecture.md)

### 2. New code goes into a domain package, not into a giant root

**You must add a feature as a package of its own under its root (`assistant/<domain>`, `node/<domain>`), never as
new files in `assistant`, `node` or `hub`.** Those roots are single packages of 60,000 to 200,000 lines and are
being split. The fast gate rejects a new production file in them against the integration base and warns when
their lines grow past the larger of 5 % and 300.
A domain package has one constructor, takes its
dependencies as small interfaces it declares itself, keeps no package-level state, takes a clock, and imports
neither its root nor a sibling domain. `assistant/agents` and `node/ports` are the models.

Details → [AGENTS/02-server-architecture.md](AGENTS/02-server-architecture.md)

### 3. A domain registers its own entries

**You must declare a route, a node method, a capability, a scope or a feature flag in the domain's own file and
append it to the shared list; you must not edit a central switch or a hub allowlist to make it work.** Handlers
bound the request body, check the caller's role, return errors through `apierr` with a stable `code`, and leave
logic to the domain. A node validates everything it is sent.

Details → [AGENTS/03-server-entry-points.md](AGENTS/03-server-entry-points.md)

### 4. Every contract change is additive and gated

**You must not rename, repurpose or remove a route, RPC method, event type, tool name, JSON field, error code or
stored identifier that another version can still use.** Add a new one, gate it behind a capability the peer
announces or a feature flag of the hello, tolerate its absence, and tolerate unknown fields and values. Change the
Go type, the wire sample in `spec/fixtures/wire/` and `web/src/lib/types.ts` together.

Details → [AGENTS/06-wire-contracts-and-extensions.md](AGENTS/06-wire-contracts-and-extensions.md)

### 5. Migrations are append-only and belong to one side

**Keep each applied SQLite migration unchanged.** Each set starts at `0001_baseline.sql`. A forward migration is
named by the UTC second it was written (`date -u +%Y%m%d%H%M%S`), lives in exactly one set
(`migrations/hub` or `migrations/manager`), and keeps the previous SQLite build working. Store methods and SQL live
in `server/internal/db`. Callers declare the narrow interface they need.

Details → [AGENTS/04-database.md](AGENTS/04-database.md)

### 6. Text for models lives in `internal/prompts`, in English

**You must not build prompt text from Go string literals, and you must not write a template in any language but
English.** One template per file, rendered by a typed function; the owner's language enters only as a name printed
with `{{lang .Language}}`. Goldens are regenerated with `UPDATE_GOLDEN=1` and their diff is the review of your
change. A message Persona types into a conversation changes together with its recogniser, and legacy recognisers
stay. A tool name is a wire name.

Details → [AGENTS/05-prompts-and-agent-tools.md](AGENTS/05-prompts-and-agent-tools.md)

### 7. Text for people comes from the catalogs, in two languages

**You must not hard-code a string a person will read.** Add the key to the namespace file in English and Simplified
Chinese (`server/internal/i18n/locales`, `web/src/i18n/locales`) and use `i18n.T` / `i18n.Err` or
`t()`. Delete a key when its last use goes: tests fail on unused keys, on missing translations and on new Chinese
literals. Comments, documents, logs and commit messages are English.

Details → [AGENTS/08-text-and-languages.md](AGENTS/08-text-and-languages.md)

### 8. Records are regenerated, never edited, and never padded

**You must not edit a generated file, a golden, a wire sample or a baseline by hand, and you must not add a line to
an allowlist to make a test pass.** Generated code comes from `schema/` through `scripts/gen/`. Allowlists and
baselines are shrink-only: either the code is wrong, or the record is regenerated with the switch its failure names
and the diff is reviewed.

Details → [AGENTS/09-testing.md](AGENTS/09-testing.md)

### 9. Keep one source of truth from the domain to the screen

**Defer optional pages and large dependencies. Keep core chat display, image handling and decoding
synchronous when the data is available.** The release build checks startup sizes to catch substantial
regressions. Never introduce asynchronous state or split a coherent operation to save a few hundred bytes.
Use the design tokens and the components of `src/ui/`. Send messages through the outbox. Colours,
radii and text sizes are tokens of `src/styles.css`. A send shows Sending, then Processing when the hub has it, and
is never repeated as a new message when its fate is unknown. Paths go through `BASE`; persisted keys through
`compatibility.ts`.

The Manager projects logical positions and ownership. Web adapters decode wire
data, pure models classify it once, and views render those models and issue actions. Keep delivery IDs separate
from authorship and native turns separate from transcript positions. Make history, live updates, navigation and
replay agree on the same visible rows. Edit a generated contract in its schema. Test the observable transition
across the boundary, including legacy data that still exists.

Decode at ingress, project typed domain values and serialize once at the outbound boundary. Never scan
serialized JSON for marker words to decide how to patch it. Never rewrite a `json.RawMessage` after
encoding or unmarshal into a slice that shares its input buffer. Forward opaque payloads unchanged.
A cached hint cannot override the current classification or advance a cursor without verified coverage.

Use synthetic golden scenarios to check behavior across real boundaries. Preserve the judgment a test
makes when combining redundant cases. A test count or a source-text match cannot establish correctness.
Keep production identifiers, messages, credentials and database rows out of fixtures.

Split by responsibility when behavior changes. Reuse existing modules and types. Avoid duplicate state, speculative
fallbacks, arbitrary limits and abstractions without a concrete consumer. Preserve the checks that enforce actual
ownership, permissions, payload integrity and once-only delivery.

Details → [AGENTS/07-frontend-development.md](AGENTS/07-frontend-development.md)

### 10. Single-Pass Test Ownership

- **Rule.** [Each check has one owner](AGENTS/design/agent-harness.md#single-pass-test-ownership).
  Coding workers run only the narrowest tests for changed files or functions, one red-to-green pass and one
  targeted rerun only if review leads to a code fix. Use Chromium only for visual UI changes. Independent
  reviewers are read-only and run zero tests. One authorized Merge-Test-Deploy agent takes the integrated
  commit straight to `sh scripts/test/release-gate.sh --mode fast`. It runs affected suites for bounded changes
  and starts full verification of that exact commit before allowing publication. High-risk or unresolved changes
  require a synchronous full pass. Only an edited merge conflict warrants a quick build before the gate.
- **Reject.** Overlapping reruns, worker full-repository suites or release gates, repeated `check-fast.sh`
  loops, reviewer test runs, and any pre-gate `check-fast.sh`, focused Vitest, Chromium or Go `-race` reruns
  by Merge-Test-Deploy.

**Run builds, type checks, tests and headless browsers on a Linux build machine when you have one; on a small
computer run them one at a time (`09`).**
Use `scripts/test/isolated.py` for script tests and `scripts/test/web_shards.py` for Vitest.
Server tests go through `scripts/test/server_test_env.py` with `-count=1` and targeted
`-run` patterns (add `-race` only on targeted tests). Skip web checks and builds when `web/` and shared wire/spec files
are untouched. Every test is a fixed unit test (no
real waiting, no child process, no listener but `httptest`, milliseconds). Compare every failure with the trunk before
you call it yours or not yours, and report what ran and what it printed.

Details → [AGENTS/09-testing.md](AGENTS/09-testing.md)

### 11. Work on a task branch; the trunk, the machines and the secrets are the owner's

**You must not merge into `main`, deploy, delete branches, restart a service, or read the owner's live
configuration unless the owner asked for exactly that.** Work on `task/<slug>` cut from local `refs/heads/main`. Commit in
Conventional Commits in English without attribution trailers. The repository configured as `origin` is the
shared remote. Local single-binary installs use `python3 scripts/source.py install` and `upgrade` (10).
Maintainers publish only through `scripts/deploy/deploy.sh` after the gate admits the exact tree under rule 10.
It updates `main` on `origin` and here and puts the release live. Reject publication on failed or abandoned
verification. Consumer updates require no publisher keys or tags. Clean up the task worktree afterwards.

Details → [AGENTS/12-version-and-policies.md](AGENTS/12-version-and-policies.md) and
[AGENTS/10-deployment.md](AGENTS/10-deployment.md)

### 12. Remove completely, add nothing speculative

**You must not leave code, tests, fixtures, text keys, mock data or documents of a feature you removed, and you
must not add a fallback, an option or a compatibility path that no caller needs today.** The exception is a reader
of data that can still exist on the owner's machines or in old transcripts: that stays until the data cannot.

Details → [AGENTS/12-version-and-policies.md](AGENTS/12-version-and-policies.md)

### 13. Front ends speak standard channels to every CLI

**Expose conversation and control through CLI-independent channels.** The same contracts carry provider and
model catalogs, efforts and quotas, token and context state, subagent lifecycle and work, settings changes,
interrupt, steer and slash command discovery and invocation. The web and Hub consume declared capabilities and
canonical events. A CLI-specific event flow or a hard-coded model-family dispatch in their production code
violates this boundary.

Every CLI implements the adapter contracts. Put native decoding, native execution and the translation of inbound
actions in its adapter, and register transformations of its outbound events and catalogs at the Persona ↔ CLI
Bridge Hooks boundary under `server/internal/node/harness/`. Add a shared channel or capability when the UI needs
more information. Use the display identity for branding.

Details → [AGENTS/06-wire-contracts-and-extensions.md](AGENTS/06-wire-contracts-and-extensions.md)

### 14. Keep the repository independent and check every commit

**Before every `git commit`, review the complete `git diff --cached` and the proposed commit message for
coupling and private data. The [pre-commit hook](scripts/hooks/pre-commit) owns the required privacy scan
and `check-fast.sh` for that commit. Both must pass.** Fix any violation before retrying. Keep the Git hooks enabled
and never bypass them with `--no-verify` or any other mechanism.

Details → [AGENTS/12-version-and-policies.md](AGENTS/12-version-and-policies.md#pre-commit-self-check)

### 15. Deterministic control plane over LLM polling

Design and review new orchestration against these principles.

1. Generic asynchronous condition watchers.
2. Monotonic, epoch-fenced task state machines with quiescence during waits.
3. Incremental cursor reads and fingerprint-pinned evidence.
4. First-class named reader and writer leases.
5. CLI-agnostic execution envelopes with normalized telemetry, repetition circuit breakers and spawn contracts.

Deterministic waiting and state relay belong to the control plane. Prompts must never delegate either to an LLM.

Details → [AGENTS/02-server-architecture.md](AGENTS/02-server-architecture.md#deterministic-control-plane-over-llm-polling)

### 16. Lifecycle Management & Non-Deadlocking Upgrade Invariants

Each lifecycle state has one writer. Activation requires a verified candidate, predecessor generation and drain receipts.
An upgrade request returns after staging. Release lifecycle locks before I/O, callbacks, child waits or peer calls.
Keep owner input, control, interaction answers and completion receipts available through a drain. Preserve owner input
order and distinguish native acceptance from application. Restore session identity and rebind tools before readiness.
Treat incomplete inventories as unobserved and commit review effects with their processed-event receipts.

**An update interrupts no Agent and waits for none to be idle.** The hub's blue-green switch and a computer's update
(its runners drain at each turn's end) keep every turn running, so put a release and the computers on it as soon as
they are ready. A release or an update never needs the node's service restarted, and you do not restart it.

Details → [AGENTS/13-lifecycle.md](AGENTS/13-lifecycle.md) and
[AGENTS/10-deployment.md](AGENTS/10-deployment.md#updates-interrupt-nothing)

### 17. Anti-regression laws

**You must hold every change to these five.**

1. Every cross-process state names one single owner; clients display server-owned state and never infer it from
   heuristics.
2. Absence in a list means "gone" only when the list is explicitly marked complete.
3. Every automatic wake, poll or retry has an explicit upper bound and a visible stopped state.
4. A fix spanning two or more layers (Node, Hub, Assistant, Web) ships with a cross-layer replay test.
5. Integrations touching the same state machine re-run that state machine's full test suite.

Details → [AGENTS/09-testing.md](AGENTS/09-testing.md)

---

## Index of the detailed rules

| No. | File | Contents | Read it when |
| --- | --- | --- | --- |
| 01 | [01-project-overview.md](AGENTS/01-project-overview.md) | What Persona is, its processes, technology, directory map, the path of one message | You are new here or cannot tell where a change belongs |
| 02 | [02-server-architecture.md](AGENTS/02-server-architecture.md) | Parts and dependency direction, the hub's limits, domain packages, guards on layering | You add a package, a file in a root, an import, a listener or a child process |
| 03 | [03-server-entry-points.md](AGENTS/03-server-entry-points.md) | Routes, node calls, events, handler shape, errors, loops | You add or change a route, an RPC method, an event or a client-visible error |
| 04 | [04-database.md](AGENTS/04-database.md) | Migration sets and rules, stores, settings, secrets, files on disk | You add a table, a column, a query, a setting or a data file |
| 05 | [05-prompts-and-agent-tools.md](AGENTS/05-prompts-and-agent-tools.md) | Templates, English-only, goldens, injected messages, agent-to-agent messages, defining a tool | You change anything a model reads or a tool it can call |
| 06 | [06-wire-contracts-and-extensions.md](AGENTS/06-wire-contracts-and-extensions.md) | Contract packages, compatibility rules, samples and fixtures, generated code, extensions, runtimes | A change crosses a process boundary or touches `schema/`, `spec/`, `sdk/`, `integrations/` |
| 07 | [07-frontend-development.md](AGENTS/07-frontend-development.md) | Web app structure, lazy loading, data access, design rules, checking a change | You touch anything under `web/` |
| 08 | [08-text-and-languages.md](AGENTS/08-text-and-languages.md) | The three kinds of text, adding a string, what the catalog tests require | You write any string a person or a model will read |
| 09 | [09-testing.md](AGENTS/09-testing.md) | Test commands, experiments, measurements, red runs, writing tests and regenerating records | You run, add or report on tests or experiments |
| 10 | [10-deployment.md](AGENTS/10-deployment.md) | What runs where, the deploy command, changes that affect a running system | You are asked to deploy, or change start-up, update or restart behaviour |
| 11 | [11-naming-and-modules.md](AGENTS/11-naming-and-modules.md) | Names of files, packages, identifiers and stored things; module boundaries; comments | You create a file, a package, a key or a name another part reads |
| 12 | [12-version-and-policies.md](AGENTS/12-version-and-policies.md) | Git workflow, commits, privacy, design rules, the full prohibited and required lists | Before your first commit, when codifying a rule or when unsure what is allowed |
| 13 | [13-lifecycle.md](AGENTS/13-lifecycle.md) | State ownership, admission, locks, handover, recovery and receipts | You change lifecycle coordination, delivery, recovery or readiness |

## Documentation ownership

**Keep only lasting guidance in `AGENTS/`. Delete temporary documents before merging completed work.**
Keep task plans, breakdowns, migration notes, progress reports and intermediate results in the conversation.
When a task finishes, immediately move any lasting decisions into the existing guide, delete its temporary
Markdown and any empty plan directories, and clear every link and source reference in the same change.
Keep unresolved design constraints with the relevant subsystem. Check references before deleting a plan.

The [reference index](AGENTS/README.md) links the permanent architecture, protocol, lifecycle, release,
testing and product references. Keep this root entry short. Extend the guide that owns the rule before
adding another page. Keep JSON schemas, fixture data and executable examples beside their producers. The model templates under `server/internal/prompts/`, the two-level tool docs under
`server/internal/assistant/tooldocs/tool_docs/` and the redistributable Skill packages under
`server/internal/assistantskills/builtin/<skill>/` are runtime inputs.
Preserve their package paths. The SDK publisher copies the documented templates into its output.

Change the guide that owns a rule when the rule changes. Keep behavior descriptions in the corresponding
reference and update them when the implementation changes. Follow [testing](AGENTS/09-testing.md) for commands
and [repository policy](AGENTS/12-version-and-policies.md) for the pre-commit checklist and Git workflow.

---

## Keeping these documents in step

Your context window is limited: every stale or irrelevant line you read is a line of code or rule you could not
load. The same holds for these files. They record **patterns, global conventions and core infrastructure**, never a
single route, screen or test. After each change, decide: did it alter a pattern these files describe? If so, update
the owning file, briefly, in the same commit. If not, write nothing.

### Changes that require an update

| Code change | File to update | What to update |
| --- | --- | --- |
| A top-level directory, a program in `server/cmd/`, a process or a link between processes is added or removed | `01`, and the tree below | The table or diagram that names it |
| A layering rule, an `archguard` rule, the shape of a domain package or of a composition root changes | `02` | The dependency table, the guard table or the skeleton |
| The way routes, node methods, capabilities, scopes or events are registered or encoded changes | `03` | The registration table and the handler shape |
| The migration naming or freeze rule, the store pattern, the settings registry or the data directory layout changes | `04` | The affected rule table |
| The template rules, template functions, golden workflow, injected-message recognition or tool definition steps change | `05` | The affected section |
| A contract package is added, a compatibility rule changes, a schema gains a generated output, the extension guarantees change | `06` | The package table, rule table or generator table |
| The web entry points, the lazy-loading mechanism, the store or API conventions, a design rule or the build checks change | `07` | The affected table or rule |
| A language is added, the catalog layout or a catalog test rule changes | `08` | The affected table |
| The test runner, its flags, the partition list, a regeneration switch or the required checks change | `09`, and the commands below | The command block or the record table |
| `scripts/deploy` behaviour, the service layout or the update mechanism changes | `10` | The affected table |
| A naming convention or a module boundary changes | `11`, and the naming table below | The affected row |
| The git workflow, the privacy scan, or a prohibited or required item changes | `12`, and the two quick lists below | The affected row, in both places |
| Lifecycle ownership, coordination, recovery or receipt rules change | `13` | The affected invariant and its verification |

### Changes that do not

| Code change | Why |
| --- | --- |
| A new route, tool, page, component, table or setting that follows the existing pattern | The code is the record; these files hold patterns |
| A bug fix that changes no interface | Implementation detail |
| Refactoring inside a package, performance work | The pattern is unchanged |
| Copy, layout or style changes | Interface detail |
| A new private function or type inside a package | No effect across packages |
| A dependency version bump | Not an architectural change |
| New tests for existing behaviour | Tests explain themselves |
| A domain changes ownership | Update the responsibilities in `02` |

### What each file may contain

| File | Only | Never |
| --- | --- | --- |
| `AGENTS.md` | Constraints, the index, these tables, the quick reference | Code, per-feature detail |
| `01` | What the system is and where things are | Rules of how to write code |
| `02` | Layering, package shape, layering guards | Route or prompt details |
| `03` | How entries are registered, handler and call shapes | A list of routes or methods |
| `04` | Migration, store, settings and file rules | Table schemas |
| `05` | Rules for model-facing text and tools | The wording of any prompt, a list of tools |
| `06` | Contracts, compatibility, generated code, extension guarantees | Field lists of any message |
| `07` | Web structure, data access, design rules | The layout of any screen, a component catalogue |
| `08` | Which text goes where and how to add it | Any string or glossary |
| `09` | How to run, read and write tests and measure outcomes | Any test's assertions, lists of known failures |
| `10` | How deployment works and what is off limits | Machine names, addresses, credentials |
| `11` | Naming and module conventions | Lists of existing names |
| `12` | Workflow, policy, the two complete lists | Technical how-to that belongs to 02 to 11 |
| `13` | Lifecycle ownership, synchronization, readiness and handover | Adapter-private protocol details |

---
