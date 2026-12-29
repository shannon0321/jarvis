# Wire contracts, compatibility and extensions

> What crosses a process boundary, how it stays compatible while parts are upgraded one after another, and what the
> schema, fixture and SDK directories are for. Read this before you change a type in a contract package, a JSON
> shape the web app or a node reads, anything under `schema/`, `spec/` or `sdk/`. You usually arrive
> from core constraint 4 of `AGENTS.md`.

---

## Contract packages

| Package | What crosses | Between |
| --- | --- | --- |
| `internal/proto` | Client API and node protocol types, client feature flags | hub, node, web app |
| `internal/harnesswire` | How a message is delivered, and what becomes of a refused one | manager, node |
| `internal/rpc` | JSON-lines RPC framing, lanes, resume | hub, managers, nodes |
| `internal/nodeproto` | Node handshake: version, announced capabilities, event and error codes | manager, node |
| `internal/assistantwire` | Bus methods, events, route list, snapshot, node method names | hub, assistant |
| `internal/devicewire`, `extwire` | The same for the device and extension managers; route scopes | hub, devices, extmgr |
| `internal/connectorwire`, `aiwire`, `dialogwire`, `repositorywire` | Inbox things, model configuration, terminal dialogs, repository identity | as named |
| `internal/a2awire` | The A2A v1.0 model (Agent Card, Message, Part, Task, Artifact, JSON-RPC), bindings, trust zones, pull-lease bodies | assistant, external Agents |
| `sdk/go/wire` | The extension protocol, generated from `schema/extension/` | extensions, extmgr |

A contract package holds types, constants and trivial pure helpers. It imports only the standard library and other
contract packages, and carries no business methods. A new `*wire` package is listed in
`archguard/testdata/contracts.txt`.

## Compatibility: parts of different versions always meet

The hub, the manager and each computer's node are replaced at different moments, and a web page loaded yesterday
talks to today's hub. So every contract change is **additive and gated**:

| Rule | In practice |
| --- | --- |
| No capability means an old peer | Ask `NodeAnnounced` or read the `features` of the hello. Never guess from a version or build string |
| Add, do not change | A new field, method, event or route. An old reader must still work without it; a new reader must still work when it is missing |
| Unknown is tolerated | Decoders skip unknown fields, flags and enum values. Generated TypeScript enums stay open |
| A new value of an existing parameter is ignored by an old peer | Read back what was applied before you report success |
| Names are data | Route patterns, RPC and tool names, JSON fields, error `code` strings and stored identifiers are never renamed. The product's former spellings (headers, tags, tool aliases, storage keys; `server/internal/compat`, `web/src/lib/compatibility.ts`) are still read and, to a peer without `persona_contracts_v1`, still sent |
| Security is not relaxed for compatibility | An old peer that cannot prove something is refused |

Compatibility readers for a client that can no longer connect (the removed native apps) may be deleted. Readers for
data that can still be on the owner's machines may not (`04`).

## Harness boundaries

Expose agent capabilities as shared channels. Each harness adapter implements the channel and normalizes its native
events before publishing them. Put harness-specific behavior in an adapter hook at that boundary. The hub relays the
channel and Web reads its standard fields without branching on harness identity or native tool names. Execution
checklists arrive as ordered `PlanFacet` snapshots and file changes use the standard edit/write tool and outcome fields.

## Samples and fixtures

| Directory | What it pins | How to update |
| --- | --- | --- |
| `spec/fixtures/wire/` | A JSON sample of every message the hub sends a client | `go test -count=1 ./internal/hub -run '^TestWireSamples$' -update`, then read the diff as the review of your contract change |
| `spec/fixtures/<topic>/` | Behaviour cases read by **both** Go tests and web tests (injected messages, deep links, permission modes, to-do views) | Edit the case file; both sides must pass |
| `server/internal/hub/testdata/route_scopes.txt` | Every route and the scope an extension token needs | `PERSONA_UPDATE_ROUTE_SCOPES=1 go test ./internal/hub -run TestRouteScopes` |

Use the generated wire types for schema-backed fields. History pages, payload references, fragments, text patches and native turn boundaries
come from `schema/wire/transcript.schema.json`. Logical input positions, handoffs and decision receipts come from
`schema/wire/continuity.schema.json`. The Go producers own the JSON samples. The web reader
normalizes rows into the client Item type. For core records, change the Go type and its encoder first.
`server/internal/proto/wireschema` derives field names, presence and nullable values from those producers.
Keep the normalized overrides in `web/src/lib/types.ts` limited to client behavior and version compatibility.
Run the schema check and the matching consumer tests for contract changes.

## Schemas that generate code

| Source of truth | Generates | Command |
| --- | --- | --- |
| Go records and encoders in `server/internal/proto` | `schema/wire/core.schema.json` and `web/src/lib/core-wire.ts` | `python3 scripts/gen/extension_schema.py --wire-only` |
| `schema/wire/transcript.schema.json` | `web/src/lib/transcript-wire.ts` | `python3 scripts/gen/extension_schema.py --wire-only` |
| `schema/wire/continuity.schema.json` | `server/internal/proto/continuity_gen.go` and `web/src/lib/continuity-wire.ts` | the same |
| `schema/wire/request-state.schema.json` and `session-state.schema.json` | `web/src/lib/request-state-wire.ts` and `session-state-wire.ts` | the same |
| `schema/wire/todo-view.schema.json` and `recents.schema.json` | `web/src/lib/todo-view-wire.ts`, `recents-wire.ts`, `server/internal/assistantwire/todo_view_gen.go` | `python3 scripts/gen/extension_schema.py` (`--check` compares) |
| `schema/wire/turn-model.schema.json` | `server/internal/proto/turnmodel_gen.go`, `web/src/lib/turn-model-wire.ts` | the same |
| `schema/extension/*.json` | `sdk/go/wire/wire_gen.go`, `sdk/ts/src/wire.ts`, `web/src/lib/extension-wire.ts` | the same |

You never edit a generated file; you edit the schema and run the generator. A fixture sample names exactly the fields
its schema has.

## Standard CLI channels

The Web reads provider and model data, context and usage, turn and child activity, and command catalogs from
standard channels. It derives model, effort, permission, interrupt and steer controls from capabilities. The
Hub relays those channels using the same wire types as every other client. Command execution and its argument
hint come from the command catalog. Busy delivery policy distinguishes immediate steering, native queuing,
Persona queuing and refusal. Native steering fails when there is no active turn to accept it.

The command catalog and skill picker share an execution scope. Runtime drivers publish the inventory of their
own connection through the command bridge. The node binds opaque skill references and rechecks them at send
time. Only a driver advertising the catalog contract receives resolved skills. Keep paths inside the node.

The adapter owns its native protocol, and it translates the actions it is asked for. Register transformations of
its events and catalogs on its Bridge Hooks at the Persona ↔ CLI boundary under `server/internal/node/harness/`:
they operate on canonical turn, subagent, context and catalog values before publication. Keep provider aliases,
native command translation and raw event filtering at this boundary. The lifecycle hooks in `hookwire` retain
authority over permission decisions and managed task gates. Each tool call is judged on one plane: the manager runs
`PreToolCall` and `PostToolCall` for Persona's own and brokered tools (`manager_mcp_hooks_v1`), a node for its CLIs'
native tools, keeping the manager's last rules while it does not answer. Built-in gates are no user rules.

Declare the native success signal and the quiet exits and reaps that preserve a completed turn in
`harnesspolicy.Engine.Lifecycle`. Register it on `BridgeHooks.Lifecycle`. The adapter feeds the bridge the
native result. A driver whose session ends with its process also reports that boundary. A resident
conversation stays idle when its disposable worker exits. The session channel carries availability in
`status` and a clean retirement in `capabilities.stop_cause`. The Manager owns the resulting `state` and read
watermark. Preserve both through runner handover and compact session lists.

`SessionStart`, `PreCompact` and `NodeUpgrade` only watch (`hookwire.Event.ObserveOnly`): their rules decide and add
nothing, whatever their mode, and no session start, compaction or node update waits for them. Built-in gates still
answer in line (compaction recovery at `SessionStart`). Claude Code reports its own compactions through its
`PreCompact` hook, registered `async`; the node reports the ones Persona starts on other CLIs; `NodeUpgrade` is each
step of a computer's update as the manager keeps it. A computer without rule modes (`hooks_v2`) is sent none of them.

Managed supervisor starts use the adapter's declared role capability and a reserved session ID. The Manager
saves the role and scope before native startup so the session's MCP ticket can discover the right catalog from
its first request. Discovery resolves the reserved identity in the Manager's store. Action authority begins when the
to-do links the native session. Bridge Hooks confirm native tool readiness before the Manager sends the first input.
A legacy resident that clears the session ID during startup can relay metadata for the reserved ID after validating
the ticket. That metadata request carries no tool-call authority. Later wakes carry the current scope epoch. Adapters
with a private catalog synchronize it before delivery, and session-scoped tool calls use current Manager authority.

Use an additive wire field and an announced capability for new behavior. Preserve unknown or absent readings
as such. A subagent that has an addressable session supplies that address in its facet. Hub and Web code
uses the same facet and controls for every CLI. `scripts/test/check-fast.sh` rejects new CLI-dependent event
branches and hard-coded model-family dispatch in shared consumers.

## Extensions

An extension is a package with a manifest (`persona-extension.json`): what it contributes, which permissions it asks
for, and optionally a program that speaks JSON frames or HTTP on a unix socket. Everything about extensions belongs
to the manager (`internal/extmgr`, `internal/extension`); the hub only relays their routes.

What the server guarantees to the owner, and what your change must keep true:

- An extension's token opens only the routes whose scope it was granted.
- Its secrets are decrypted only in the manager; its program is a sandboxed child of the manager with an egress
  proxy and no ambient authority.
- Its views are validated against the schema before the web app draws them.
- A crash or removal of an extension changes nothing a client sees outside that extension.

`sdk/go` is a **separate Go module** that imports nothing from the server; the server depends on it through a
`replace` (`TestTheSDKStandsAlone` in `server/internal/archguard` holds it to that). Built-in extensions use only the
SDK and the standard library. `sdk/ts` is the same contract for TypeScript; the trusted Deno adapter
(`server/internal/extension/denohost/adapter.mjs`) is built from it with `scripts/gen/deno_adapter.sh` and must be
regenerated when `sdk/ts/src` changes.

## Reference documents

| Document | Use it for |
| --- | --- |
| `AGENTS/protocol/protocol.md` | The routes and WebSocket frames the web app and nodes speak |
| `AGENTS/protocol/agent-states.md` | What each session state means and when it changes |
| `AGENTS/protocol/connector-protocol.md` | The protocol between the manager and a connector program |
| `AGENTS/protocol/deep-links.md` | The link forms, pinned by `spec/fixtures/deep-links/` |
| `AGENTS/integrations/runtimes.md` | The socket protocol and SDK of headless agent runtimes |
| `AGENTS/contracts/extension.md`, `AGENTS/contracts/wire.md` | The map of each schema family |
| `AGENTS/fixtures/README.md` | What each fixture directory pins and who reads it |

Behaviour is what the server and its tests do. Where a document differs, the code is right: correct the document in
the same change, or delete the passage.

## CLI adapter channels

The Web and Hub consume Persona's common launcher, model catalog, session capability, event and control contracts.
Expose a channel once for the data or action it represents, including token and context state, subagent events,
model, effort and permission changes, interruption, steering and slash commands. Each CLI adapter implements the
channels it supports and advertises those capabilities. Native protocol differences stay in the adapter, behind the
Persona ↔ CLI boundary. Keep launcher- or model-specific parsing out of the Web and Hub.

**Rule.** A terminal adapter projects the engine's switch policy only for operations its pane driver supports.
Keep a runtime's negotiated choices intact. **Reject** granting a terminal a managed-only operation or filling a
missing target by name when either switch field was declared. Only legacy terminal rows need inference.

The fast gate (`scripts/ci/cli_channels.py`) counts the places in the server and the Web that choose by a CLI's name,
outside its adapter, the table of the CLIs (`server/internal/harnesspolicy`) and the marks. A change may move them and
remove them; it may not add to them.

## Agent runtimes

The node drives three CLIs through three protocol families: Claude Code over Stream-JSON, Codex (and compatible
CLIs) over the App-Server JSON-RPC, Antigravity over the standard ACP. `harnesspolicy.Engine` is the single declaration of each
engine's family, model-switch and busy-send behaviour, permissions, dialect features and static harness facts (what
`node/harnesscaps` projects onto session rows and `harnesspolicy.DescribeLauncher` onto launchers); the native profiles,
session rows, runtimes and launcher pickers read it instead of naming a CLI. Every launcher in a list says which CLI it
starts (`agent_type`) and what its sessions can do (`harness`): the node says both for its own, and the manager reads them
in one place (`assistant/launcher_kind.go`), where a launcher that a node does not list can do what the computer's own of that
CLI can. Nobody else works a CLI out from a launcher's name or from an empty field. A send an adapter refuses without delivering it
carries a canonical code, and `harnesswire.SendRefusalOf` says whether it is held, retried or failed. The Claude Code
plugin the node installs is embedded from `server/internal/claudeplugin/plugin`. Other agents in a terminal (herdr) are
listed terminal-only, and a runtime on the node's socket may still bring its own agent.
