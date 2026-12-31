# Server architecture

> The layering of the Go server and the rules tests enforce on it. Read this before you add a package, a file to
> `assistant`, `node` or `hub`, an import between parts, or anything that starts a process or opens a listener. You
> usually arrive from core constraints 1 and 2 of `AGENTS.md`.

---

## Simplicity first

Remove or simplify the mechanism that causes the failure. Keep checks that enforce real invariants and challenge
defensive branches that multiply states and make the system harder to maintain.

## The parts and the direction of dependencies

```
cmd/<program>  →  a root (hub | assistant | devices | extmgr | node)  →  its domain packages  →  platform packages
                                                                            (never back up, never sideways)
```

| Part | Packages | May import | Must not import |
| --- | --- | --- | --- |
| Hub | `hub`, `hubedge`, `hubcli`, `db/hubstore` | contract and platform packages | any manager, `db/managerstore`, `node`, connectors, `ai` |
| Manager domains | `assistant`, `devices`, `extmgr`, `db/managerstore` | contract and platform packages, their own domains | `hub`, `db/hubstore`, sibling managers, `manager` |
| Manager process | `manager` | manager domains, contract and platform packages | `hub` |
| Node | `node`, `nodecmd`, `link` | contract and platform packages, its own domains | hub, managers, `db`, any database driver |
| Domain package | `assistant/agents`, `node/ports`, ... | platform and contract packages | its root, a sibling domain |
| Contract package | `proto`, `rpc`, `nodeproto`, `*wire` | the standard library and other contract packages | everything else |

The composition roots are `hub.Run` (`hub/hub.go`), `manager.RunAssistant` and the configured manager entry point
(`manager/composition.go`), and `node.New`. The manager process constructs `assistant`, `devices` and `extmgr` and
wires them through consumer interfaces and the `devicewire` and `extwire` contracts. The domain constructors wire
their own subpackages.

The node's runtime host owns managed CLI sessions and projects their structured events into common session and
item contracts. The terminal host owns shell panes, terminal-hosted agents and interactive child panes opened
through `personad tty-exec`. Managed CLI drivers report unmapped protocol frames through the diagnostics domain.

CLI adapters construct native arguments and use the selected launcher. The node resolves managed entries through
`personad launch`, pins installed native executables before profile isolation and resolves custom shell entries in
the user's interactive shell. An Agent runtime replaces a native launcher in the shared picker only when that
launcher also supports assistant conversations. Apply the node's per-launcher environment at the process boundary.
Adapters start agent processes on demand.
Background discovery and reconnect only read saved state or attach to processes the user already started.

**Rule.** Apply the same reply boundary to cumulative assistant text, final transcript items and
Manager history, including records from older runners. Preserve the input position and genuine
user and tool records. See `textfmt.CutPromptEcho` and `assistant/history`.
**Reject** treating a generated input frame as part of a reply, applying the rule to individual
transport patches, or relying on a renderer to hide private text.

## The hub is only a communication center

The hub authenticates, routes, relays and serves files. It calls no model, reads no manager file, owns no product
table and answers only the routes listed in `hub/testdata/hub_routes_allowed.txt`. A manager route is relayed
automatically from the manager's route list (see `03`), so adding one never touches the hub. If your change needs
the hub to "know" something about a task, a to-do, an inbox item or an agent, it belongs in a manager.

## New code goes into a domain package

Keep service construction, registration and transactions spanning domains at the composition root. A domain
owns its state transitions and exposes operations to its callers. Put records shared by several domains in
one stable package. The root supplies capabilities through interfaces defined by their consumers.

| Owner under `server/internal/` | Responsibilities |
| --- | --- |
| `assistant/schedule` | Routines, follow-ups, briefing claims, clocks, recovery and retry |
| `assistant/models`, `assistant/settings` | Catalog and launcher policy, health and profiles, settings authorization and validation, model configuration updates (`settings/modelconfig`) |
| `assistant/todo`, `todorecord` | Inventory, membership, ordered publication, shared assignment and review records |
| `assistant/inbox`, `assistant/channels` | Source state, item handling, grouping, delivery and channel receipts |
| `assistant/inboxconsumers` | What handles an Inbox item's new version, the delivery ledger and its flow view |
| `assistant/bricks` | The owner's configuration bricks (the tool policy, compiled by `assistant/sessioncap`, and lifecycle hooks, run by `hookwire/eval`): what a change does, the candidate beside the one in force and its card |
| `assistant/tooldocs` | Two-level English MCP tool documentation served by `tool_info(name, topic?)`, with embedded `tool_docs/` (`_shared/` + per-tool `SKILL.md` and `references/*.md`) and optional local overlay under `~/.persona/tool_docs/` |
| `assistant/wiring`, `db/wiringstore` | Settings › Capabilities: what is wired up, read from what the manager holds (no computer asked, nothing written), its pauses and dry run, and the record since the restart |
| `assistant/rowsync`, `hub/syncrows` | The changed rows of the shared lists: what the manager sends of them, and the hub's bounded in-memory relay to the apps |
| `assistant/uiprefs` | The extension cards' arrangement and the browser preferences every app follows, their revisions and checks |
| `assistant/owner` | The owner's name, team, photo and colour, and their checks |
| `assistant/dispatchguard`, `assistant/viewmemo`, `assistant/waitreport`, `assistant/workspaces` | Opt-in per-conversation dispatch guards, bounded live-view feed memo, MCP wait state reporting and workspace snapshot discovery |
| `assistant/rooms`, `db/roomstore` | Chats shared with a colleague on another installation: their lines, the exchange between the two hubs, when the assistant is told ([Shared chats](protocol/rooms.md)) |
| `assistant/roomlink` | A shared chat's call to the colleague's hub: the guarded request, its limits and what a refusal comes to |
| `assistant/tasks`, `assistant/supervision`, `assistant/conversation` | Placement, brief clocks and launch, supervisor queues and review, conversation relays |
| `assistant/continuity`, `assistant/rollover` | What a conversation that lost its context forgets and is given back; when the main one goes on in a fresh native segment |
| `assistant/rooms/roomagent` | The assistant in a chat shared with a colleague: its conversation there, its tools, the task cards, what the colleague sees it at, the push and the look at the owner's line ([Shared chats](protocol/rooms.md)) |
| `proto`, `harnesspolicy/codexinventory` | Wire records own session visibility and inventory precedence. Devices filters the handoff before disclosure. Reject independent server-ID merges in transport code (`TestCodexInventoryLegacyHandoff`) and Hub dependencies on the harness policy. |
| `node/harness`, `node/gates`, `node/computeruse` | Native driver behavior, approvals and grants, desktop interactions |
| `node/machine`, `node/files` | Machine observations and worktrees, path policy and mutations |
| `node/assistantrt`, `node/sessions` | Headless lifecycle, queue and recovery, session state, history and watches |
| `node/segmentjournal` | Node admission grants and physical receipts for the Manager's logical dispatcher |

The fast gate (`scripts/ci/root_package_growth.py`) holds every package to 80 production files and 15,000 lines.
A package already above either ceiling at the integration base adds no production file; only `proto` may add a
`features_<domain>.go`. Its lines may grow by the larger of 5 % and 300 lines before the gate warns, and a
warning does not fail it. Check actual callers and task ownership as well as package sizes.

- You add a feature as a package of its own under its root (`assistant/<domain>`, `node/<domain>`), not as files in
  the root. `assistant/agents` and `node/ports` are the models to copy.
- The package has **one constructor** that takes its dependencies as **small interfaces it declares itself**, grouped
  by purpose (a store, the node calls, a clock, a logger). The root implements them in one adapter file
  (`assistant/agents_domain.go`).
- The package keeps **no mutable package-level state** and reads the environment only in its constructor. State lives
  on its struct, so its tests run in parallel.
- It takes a **clock** wherever it waits, stamps or expires; its tests drive a fake clock and never sleep.
- The root keeps the names the outside sees (routes, RPC methods, tool names, table names). A move changes no
  behaviour.

Skeleton of a domain package:

```go
package widgets

type Store interface { // only what this package calls
	InsertWidget(ctx context.Context, w Widget) error
}
type Clock interface{ Now() time.Time }

type Dependencies struct {
	Store func() Store
	Clock Clock
	Logf  func(string, ...any)
}

type Domain struct{ /* fields set from Dependencies */ }

func New(deps Dependencies) *Domain { /* default the clock, copy the fields */ }
```

Inside a root you are still allowed to fix and change existing files. What you must not do is add a new feature
there, add a package variable that a test has to flip, or add an import the table above forbids.

Assistant history reads native bytes through `history.PhysicalSourceReader`. The composition root supplies the direct device or owner-bus transport and the conversation availability fence. Durable and logical projections can request native data through that port. A native read must never dispatch through either projection again. Shared history records live in `conversationlog`; the storage adapter owns SQLite queries.

## Deterministic control plane over LLM polling

Apply these principles when designing and reviewing features. Reserve model turns for decisions that require
judgment. Prompt-driven polling and state relay are forbidden.

1. **Generic asynchronous condition watchers.** Represent conditions, deadlines and cancellation as data.
   Observe authoritative changes, evaluate conditions in code and emit an idempotent wake on meaningful transitions.
2. **Monotonic epoch fencing and quiescence.** Persist task epochs. Bind scheduled actions to their task and epoch
   and validate them at wake admission. Reject superseded work. Suppress routine supervision during human or
   external waits and admit one wake for a resolution or the current deadline. Project cards and badges from the
   same state.
3. **Incremental reads and fingerprint-pinned evidence.** Scope cursors to their read views and return bounded
   changes or an explicit unchanged result. Bind evidence to the version and fingerprint of the checked subject.
4. **Named reader and writer leases.** Use a shared authority for named resources, with shared readers and
   exclusive writers. Specify acquisition, renewal, expiry and fencing.
5. **CLI-agnostic execution envelopes.** Normalize identity, lifecycle and telemetry before orchestration.
   Stop repeating an action against unchanged state. Define spawn inputs, capabilities and completion signals.
   Translate native protocols at the adapter boundary.

The Manager follows canonical tool observations of supervised sessions. The repetition gate lives in
the task ledger and fences new managed inputs until the owner resolves the matching generation. A
watch continues evaluating during the gate and can deliver its wake once the gate opens. A model
input fence does not own or stop the node's process or background jobs.

A supervisor Agent rules on the worker turn its last message told it of, and the worker may have started another
since. Each verdict, question and block it records leaves a `verdict_turn` work event that sets the two turns side by
side (`assistant/supervision/verdict_fence.go`). It observes only. Refusing a superseded verdict waits until every
runtime is seen to name its turns steadily, and belongs inside the ledger write's guard.

## Rules that tests enforce

Each of these fails `go test` in the named place. None can be satisfied by adding a line to an allowlist: the lists
are shrink-only, and a stale entry fails too.

| Rule | Where it is checked |
| --- | --- |
| Parts and sibling managers stay apart transitively. Sibling managers also keep each other's implementation out of their tests | `archguard` `TestPartsStayApart`; `cmd/persona-{hub,manager,node}` link guards with `internal/depguard` |
| Domain packages import neither their root nor a sibling | `archguard` `TestPackageRules`, baseline `package_rules_baseline.json` |
| Direct writes of variable-length collections from Assistant to settings stay on the frozen list | `archguard` `TestSettingsCollectionWritesStayFrozen` |
| Hot transcript, stream, state-writer and history projection packages keep exact direct source imports across build tags and exact transitive project dependencies | `archguard` `TestHotPathDependencies` |
| Contract packages are pure; every `*wire` package is listed | `archguard` `TestContractsArePure`, `testdata/contracts.txt` |
| The hub answers only its own routes, imports no manager or manager store, calls no model | `hub/architecture_guard_test.go`; `archguard` `TestPartsStayApart` |
| Resident replacement uses the coordinator, and lifecycle critical sections operate on local state | `archguard` `TestResidentHandoverHasOneEntryPoint` and `TestLifecycleStateTransactionsAreLocal` |
| Every listener comes from `osproc.Listen` or `osproc.FileListener`, never `net.Listen` | `archguard/listen_test.go` |
| `osproc.ReapInherited` runs before anything that can start a child process | `archguard/reap_test.go` |
| No package-level `regexp.MustCompile`: use `lazyre.New` | `internal/lazyre/guard_test.go` |
| Never the machine's time zone (`time.Local`, `time.Now().Format`): use the user's zone | `internal/tzguard` |
| No build constraint on `public` or a `ts_omit_*` tag: there is one build | `internal/update` `TestOneBuild` |
| Only listed user actions close an agent's terminal pane | `node/terminal_guard_test.go` |

Drop a stale import exception with the switch its failure message names
(`UPDATE_GOLDEN=1 go test ./internal/archguard -run '^TestPackageRules$'`). Package sizes have no baseline:
the fast gate measures them against the integration base.

## Conventions inside the code

| Topic | Convention |
| --- | --- |
| Construction | `New(Options)` or `New(Dependencies)` with injected functions and interfaces; fakes implement them in tests |
| Logging | An injected `logf(format, args...)`; messages start with the component (`"assistant: push: %v"`). No `slog`, no global logger |
| Background work | A loop is started from the root's `Run(ctx)` and selects on `ctx.Done()`; work that must outlive a request uses `context.WithoutCancel` |
| Errors | Wrap with `fmt.Errorf("...: %w", err)`; sentinels with `errors.Is`; anything a person reads is an `i18n.Err` (`08`) |
| Platforms | `x.go` plus `x_unix.go`, `x_windows.go`, `x_darwin.go`, `x_linux.go` or `x_other.go`. Linux, macOS and Windows builds of the node and link must keep compiling |
| Embedded outputs | `internal/hub/webdist` is a build output; the Claude Code plugin is embedded from `internal/claudeplugin/plugin` with no generate step |

## Traps

- A package that the hub and a manager share must not import a manager-side package: the hub would link it and the
  link guard fails.
- A test that sets a package variable or the environment cannot run in parallel; in a root restore the old value in
  `t.Cleanup`, in a domain package do not need it.
- A unix-only call in a file without a build constraint breaks the Windows build; `go vet` with `GOOS=windows` finds
  it.
- A status belongs to the component that sets it and can be skipped: do not make a status transition the only
  trigger of something that must happen.
- A reservation taken before a check is given back on every path that leaves without doing the work, or one failed
  path blocks the resource for good.
- A mutex held across a database call must not be reachable from under a lock that hot paths take.
