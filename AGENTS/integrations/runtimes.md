# Integrating Agent runtimes

Agents in Persona come from two kinds of places, integrated differently:

| | Host | Runtime |
| --- | --- | --- |
| What it is | Where the terminal lives: herdr | An Agent runtime that manages its own sessions and has no terminal (the node's Antigravity CLI and Codex companions, or an external runtime) |
| Where sessions come from | node reads panes, recognizes sessions by process, reads Claude / Codex transcripts | The runtime reports its sessions and provides their content |
| Interactions (questions / plans / permissions) | Claude Code hooks | The runtime asks itself (`interaction.create`) |
| Where the code lives | One host implementation in Persona (`server/internal/node/host*.go`) | The runtime implements the same protocol: a Go companion under `server/internal/node/harness`, or an external program |
| Per machine | herdr, the one terminal engine | Any number, alongside herdr |
| How the App knows what it can do | The host's capabilities (terminal, keys…) | Sessions carry `source_kind: "runtime"` and `capabilities` (the same fields as Codex app-server sessions), computed from the `caps` the runtime declares |

This document specifies the second kind: how a runtime plugs in, what it must implement, and how it is accepted. The wire protocol is in `AGENTS/protocol/protocol.md` ("Runtime ↔ node"); node's implementation is `server/internal/node/runtimes.go`.

## Managed CLI launchers

Persona starts managed Claude Code, Codex and Antigravity conversations through the runtime host. Their adapters use Claude's stream JSON, the Codex app-server protocol, and Antigravity's Agent Client Protocol server (`agy acp`). A declarative `stdio_stream_json` adapter maps a new CLI's frames into the same session and item contracts.

Claude Code and Codex project input, replies and tool updates as they receive native events. Their
conversation readers recover earlier items on demand. A first watch starts at the tail and the Hub fetches
the subscriber's bounded first page. A reconnect with a known cursor replays at most eight batches, with
`more_after` on the last batch when the client should continue through the history route. The Node publishes
those canonical items and lifecycle events on the standard session stream. Bridge Hooks
project controls, settings and catalogs at the adapter boundary.

Managed conversations use the selected launcher listed under Settings › Models. The node invokes a managed entry through `personad launch` to apply its saved arguments and environment. Shell aliases, functions and PATH wrappers run in the interactive shell. Use that entry point for local setup and environment exports. Forward the CLI arguments with `"$@"` and send any setup output to stderr so stdout carries the CLI's structured stream.

No adapter writes an input before its CLI has answered. A launch whose process ends before the CLI's first frame can
start again up to three times, two seconds apart (`harness.Launch`). When none comes up, the start or the send fails
as not delivered: `launch_failed`, or `unavailable` for Antigravity. A launcher that shows no CLI within two minutes is
ended, with `agent_start_stalled` or `agy_start_timeout`. A process that ends after its first frame may have done more
than Persona knows, so it is never started again for the same message. The log and `launch_failed` describe the process
by its exit status, its running time and fixed phrases, because what a launcher prints can hold credentials or a
request's text.

**Rule.** Claude Code retries a pre-frame exit only within the same eight-second early exit window as headless
chat. A later exit immediately reports `launch_failed`. A catalog probe that loses its process before the
initialization reply reports the same safe exit detail. The Manager shows `worker_starting=true` during a pending
task launch and signals `start_failed` on a confirmed refusal.
**Reject** replaying a slow failed launch, cutting short a live handshake or treating a catalog failure as
proof that a concurrent session failed. See the [launcher tests](../../server/internal/node/harness/claude/start_test.go)
and [task replay](../../server/internal/assistant/start_failed_wake_test.go).

On a Claude Code launch for a worker bound to a to-do, the configured bypass mode denies the model's
`EnterPlanMode` tool through the CLI's deny list. Explicit plan-mode launches retain their configured mode.
The managed runtime retains the worker's launch policy when it resumes the conversation.

A managed Claude Code launch that supports plugins loads the compact-only Persona hook. Its response restores
the supervisor's context before the native turn continues. If the hook cannot deliver it, the runtime retains
the checkpoint for the next message that starts a turn.

After a node restart, a message to a resumable managed conversation reopens its saved native session or thread using the saved launcher's configuration. The message goes to that same conversation. An archived conversation must be restored first, and an agent cannot wake a conversation the owner explicitly stopped.

A runtime that ends normally stops its Claude Code processes. One that crashes cannot, and `claude -p` keeps running while its background agents work, so each process is recorded with the runtime that started it. A starting runtime stops the recorded processes whose runtime is gone before a resumed conversation gets a new one.

The model panel reads the session's capabilities. A launcher change with `launcher_switch_policy: "resume"` resumes the same native conversation on the selected launcher. A change with `launcher_switch_policy: "handoff"` starts a native conversation on the selected launcher and retains the earlier history in the same logical conversation. `engine_handoff_target` advertises a supported engine change. A pick takes effect with the next owner message when the source is idle and its work has finished.

A command launched with `personad tty-exec` can open an interactive child pane. The conversation links to that pane until the command exits. A current password, verification code or confirmation prompt in that pane raises a terminal input card. A command's title, an optional prompt hint and pauses in command output do not raise a card. The node records unhandled protocol frames through `eventdiag` and the conversation shows their redacted diagnostics. An Antigravity provider failure is reported on the turn that encountered it.

## How multiple machines are aggregated

A runtime only connects to the **local** personad node (`~/.persona/runtime.sock`). Aggregating machines isn't the runtime's job; it's Persona's existing structure:

```
 phone / watch / web / Mac ── hub (one, always on) ── node (one per machine, over ssh or tailcat)
                                                 ├─ herdr: shell and interactive child panes
                                                 └─ runtime host ◄── managed CLI adapters and local runtimes
```

So a runtime on ten machines = ten machines each with a node, each runtime connected to its own node, and the hub merges them into one list (grouped by machine → space).
The runtime doesn't need to know where the hub is, open ports or authenticate (a 0600 socket for the same system user); networking (NAT, hole punching) is all handled on the node ↔ hub leg.

A runtime that can't reach the local socket (it's a long-running service: another system user, in a container, on another machine) connects the other way round and is called a **daemon**:
it opens a WebSocket endpoint and node connects to it per `~/.persona/daemons.json`, with a token. Once connected it speaks the same protocol.
The name comes from config and session ids are namespaced.

For agent-to-agent tools, use `rt.tools({sessionId})` and
`rt.callTool({name, args, session_id: sessionId})` with the executing Agent's
session ID. The node checks runtime ownership before a call. A local runtime
configuring a provider's stdio MCP server can request a ticket with
`rt.sessionToolTicket(sessionId)` when the Node advertises `session_mcp`.
Register one server named `persona` and pass `PERSONA_SESSION_TOOL_TICKET`
and `PERSONA_SESSION_ID` to its private `personad mcp` process. The current
session's role and assignments determine which tools are available, including
A2A when authorized. Keep the ticket in the MCP process environment.

## What to implement

A runtime answers these calls; the Go companions under `server/internal/node/harness` are the reference. Two are required:

| Driver method | Returns |
| --- | --- |
| `listSessions()` | Session rows: `session_id`, `title`, `cwd`, `status` (`working` / `blocked` / `done` / `idle` / `offline`), `updated_at`, `rev` (changes whenever content changes; the App fetches new content based on it), `last_text`, `space_id` / `space_name` (sessions in the same space are grouped together in the App; a runtime gives the session's directory, and the node puts the session in that folder's space on the computer, the terminal workspace rooted there when there is one: `AGENTS/protocol/agent-states.md` ("One folder, one space")), `model`; optionally `permission_mode` / `effort` (the current mode), `transcript` (this session's chat is a local Claude transcript: the content belongs to node, see "Runtimes that run Claude Code" below), `codex_thread` (this session's chat is a local Codex thread, see "Runtimes that run Codex" below), `is_subagent` / `parent_session_id` (another of the runtime's sessions started this one, see "Sub-Agents and background tasks" below), `started_at` (when the session began: a child's card counts its running time from it) and `started_by_persona` (the hub started this session through the runtime: the manager finds a start whose answer it lost among these, so say it after a restart too; a daemon's is dropped). A session `start` answered before it really began (see below) is listed with `starting: true` until it has, and once it failed as `offline` with `start_error` (why) for a while, as the node lists its own starts (`AGENTS/protocol/protocol.md` ("New session")) |
| `items(params)` | One page of items (same params and result as `session.items`: from the end backwards by `turns` / `limit`, `before_seq` to page back, `after_seq` to catch up, `from_seq` + `through_seq` for a range), with `history` and `to_seq` |

Optional (for each one present, the runtime declares the capability in `runtime.hello`; for those missing, node answers "not supported" for you and the App displays as usual):

| Driver method | Capability |
| --- | --- |
| `cursor(sessionId)` | The current `to_seq`, or `{to_seq, history}` (with history, a rewrite with the same item count can still be detected; if omitted, the `to_seq` and `history` of a `turns: 1` page are used) |
| `image(params)` / `item(params)` | Raw image data / the full text of a truncated item |
| `send({session_id, text, images, client_msg_id})` | Sending a message from the phone. **Dedup by `client_msg_id`**: the App resends on reconnect. Resolve to `{queued: true}` when the message only waits behind the running turn, so that nobody takes it for read |
| `editQueue({session_id, keep})` | `caps.queue_edit`: keep the given queue indexes in that order. Return the original `{queue, images?}`; each `images` entry is the message's image array or `null`. Refuse an empty queue with `nothing_queued`, and invalid indexes with `queue_changed`. |
| `sendNow({session_id})` | `caps.queue_send_now`: start delivering the waiting messages without waiting for the active turn to finish naturally. Refuse an empty queue with `nothing_queued`. The SDK answers `{sent: true}` on success. |
| `interrupt({session_id, cancel_queued?})` | Stop the running turn. Resolve to `{settled: true}` once the turn has actually ended, and throw when it could not be stopped; resolving to nothing means "asked to stop, not confirmed". A turn waiting on the user (a dialog, a card) must end too. Advertise `caps.interrupt_queue` only if the runtime can withdraw pending messages before stopping. For `cancel_queued: true` report the number withdrawn as `cancelled_queued` and fail with `queue_not_cleared` if inputs remain pending. |
| `rename` / `close` / `start({cwd, prompt, client_msg_id})` | Interrupt, rename, close, create from the phone (with `start` and a configured `launcher`, the new-session form gains a launcher field). If present, `client_msg_id` identifies the first message, just as in `send`. Antigravity can also receive `images` on start, with or without text. The apps offer Rename and Close on its rows from `capabilities.rename` / `capabilities.close`, which carry `caps.rename` (not on a sub-Agent's row) and `caps.close` |
| `hasLocalClient(sessionId)` | Whether this runtime's own UI is open for that session (decides who gets permission requests first, see below) |
| `unlistedTranscripts()` | The Claude session ids of sessions of its own that `listSessions()` no longer lists (archived in the runtime), or nothing while it cannot say yet; no capability is declared. See "Runtimes that run Claude Code" below |
| `modes({session_id, permission_mode, effort, model})` | Switching permission mode / reasoning effort from the phone (`caps.modes`; optional model changes require `createRuntime` option `modelSwitch: true`, advertised as `caps.model`; values are Persona's: `default` / `acceptEdits` / `plan` / `auto` / `bypassPermissions`, `low` … `max`). The apps show the mode chips on its rows whose agent is `claude` or the runtime's own (`capabilities.modes`, `AGENTS/protocol/protocol.md` "Codex sources and capabilities"). A row may take modes and model away from its own session in its `capabilities` (`modes: false`, `model: false`), and a row whose agent is not `claude` may list the levels `effort` takes for it (`efforts`, weakest first), which the apps offer alone on it, and the permission modes it takes (`capabilities.permission_modes`: `default`, its own approval, and `bypassPermissions` where it has an Allow all), between which the apps offer a two-state switch, "Launcher default" and Allow all; node drops both where the runtime declared no `caps.modes` or the row took modes away, and `permission_modes` where the Claude Code chips stand |
| `rewind({session_id, prompt, occurrence, prompts_after, restore})` | Rewinding a conversation to before one of the user's messages (`caps.rewind`): find the message by its text, its occurrence counting from the end and how many of the user's came after it, and refuse (`rewind_mismatch`) rather than cut elsewhere. Its rows may narrow it per session in their own `capabilities` (`rewind: false`), and only a row's `rewind_code: true` lets `restore: "code_and_conversation"` through (`AGENTS/protocol/protocol.md` "Codex sources and capabilities") |
| `fork({session_id, at_item_id})` | Branch an Agent or Assistant conversation (`caps.fork`) through the selected reply's turn, or copy all history when `at_item_id` is empty. Return `{session_id}` and publish the branch; an optional `session` row lists it before the next push. Refuse active turns (`fork_turn_running`) or stale replies (`fork_mismatch`). |
| `models({launcher, refresh})` / `check({launcher, cwd, prompt})` | The launcher's models as the runtime has them now (`caps.models`, the pickers' refresh) / Settings › Models "Test" run through the runtime with its own login (`caps.check`): one real prompt in the node's empty check directory, answered as `{ok, model, answer, error}` |
| `seen({session_id})` | The user saw the session in Persona (`caps.seen`): a runtime that keeps an unread mark of its own clears it, so the session is not unread in its own app too. The manager tells the node only while the runtime lists the session as `done` (unread), best effort |
| `archive({session_id})` / `unarchive({session_id})` | The runtime's own reversible archive (`caps.archive`, declared only when both exist): when the user archives a session in Persona, it is archived in the runtime too, and restored with it. Archive an idle session without stopping or closing anything (Persona refuses busy sessions first) and keep it restorable; both must be idempotent (already archived / restored is success). A runtime whose archive also stops the session, or that has no way back, leaves them out: the archive is then Persona's alone (`AGENTS/protocol/protocol.md`, "Agent session archives") |
| `listHistory({since, until, cursor, limit})` | Sessions active in a time window, archived, finished and offline ones too (`caps.history`); returns `{rows, next_cursor, complete}`. See "History" below |
| `watchChanged(id, watching, {transcript})` | The phone starts / stops watching a session (when a new node connects or the runtime stops, all stop): for runtimes that only follow a session while someone is watching. A watch is the one sign that someone has the chat open: every App watches a chat it opens, the manager watches only the turn of a message a channel delivered there, and background reads never watch. A runtime that would have to start a stopped agent just to read it reads such a session only while it is watched, and answers other reads from what it already has or refuses them with `RpcError(…, 'not_loaded')` (`items`, `item`) |

In `createRuntime`'s options, a runtime that runs several Agents can also pass `launchers: [{name, model, agent, models, auto_accept}]`: besides `launcher`, the new-session form then has these entries, one per provider,
each with the Agent and models it starts; when they change later, call `rt.launchersChanged(list)`. `auto_accept: true` marks an entry whose Agents ask for approval
unless a switch is on, which its `start` turns on for `permission_mode: "bypassPermissions"`: the manager starts its own Agents there in
`bypassPermissions`, as it starts Claude Code's. An entry may say what the apps call it (`display_name`) and, when its
agent is not Claude Code, the permission modes a start on it takes (`permission_modes`): New Agent then offers those ("Launcher default", sent as no
mode, and Allow all with two of them) and only the efforts its model lists, rather than Claude Code's five modes or none.
`start` also receives the form's choices (`launcher`, `model`, `permission_mode`, `effort`,
`workspace_id`) and the id the hub named for the new session (`session_id`): give the session that id when it is valid and no
session of the runtime's has it, so that a start whose answer the hub never got is found by it; otherwise pick one's own. See
`AGENTS/protocol/protocol.md` ("Runtime ↔ node"). A `start` that takes longer than the node waits (30 s) may answer with the row the session
will have, `starting: true`, and finish in the background: keep listing that row until the session runs, and should it fail, list it
as `offline` with `start_error` for a while rather than letting it vanish; a message sent to it meanwhile waits for it (resolve to
`{queued: true}` when it goes later than the call's wait), and is refused once the start failed.
The node does not take a session it saw listed only as starting or as failed for one of the runtime's once it leaves the list. `readonly: true` (`caps.readonly`): a `start` with `permission_mode: "plan"` runs in a read-only mode before its first prompt, or throws `readonly_unsupported` — never falling back to a writable
provider. Without it the node refuses plan starts for the runtime itself. Task prompts can describe limits independently of the configured permission mode.
The manager requires `unattended_read_only_v1` to start a specialist in `permission_mode: "readOnly"`.
The runner must advertise `caps.unattended_read_only` and keep the sandbox read-only across turns and resumes.
On Codex, pair `never` with `default_tools_approval_mode = "approve"` only on the ticketed Persona MCP
server. The Manager authorizes each call. Verify actual tool results and delivery receipts because
Codex can finish a turn successfully even when it rejected every call.
Reject interactive escalation and writable execution. Ordinary `plan` support alone is insufficient.
A launcher entry may carry `prompt_optional: true`: a Codex one the runtime starts with no first message too, so the apps do not ask for one.

A runtime reports what happens with the notifications of the protocol (`AGENTS/protocol/protocol.md`, "Runtime ↔
node"): its session list (`runtime.sessions`), new content (`session.items`, each batch continuing the previous one),
streaming text, and cards a person must decide (`interaction.create`). A send it refuses without delivering carries
a canonical code with `{"delivered":"none"}` (`harnesswire.SendRefusalOf` says whether it is held, retried or failed).
One that may have arrived all the same says `{"delivered":"unknown"}`, and so does the node by itself for a runtime that
ends, or gives no answer in time, once it was given the message: nobody sends that one again on their own.

## History

The list carries only recent sessions (`rt.recent`). A caller reading an older period (an extension looking back 90 days) asks for sessions by a time window instead (`AGENTS/protocol/protocol.md`, "Session history"). A runtime that keeps older sessions implements `listHistory({since, until, cursor, limit})` → `{rows, next_cursor, complete}`:

- `since` / `until`: RFC 3339 (`until` is now when the caller left it out). A session is in the window when its time is in `[since, until)`; its time is `active_at`, else `updated_at`, else `started_at`.
- Archived, finished and offline sessions are listed too; archived ones with `archived: true`. Deleted ones never are (rows with `status: "deleted"` or `deleted: true`).
- Rows are `listSessions` rows, plus these optional fields when the runtime knows them: `active_at` (when it was last active, e.g. its last message; give it when archiving moves `updated_at`), `started_at`, `origin` (`user`, or `automation` for a session a scheduled job started) and `user_messages` (how many messages the user wrote in it).
- Newest first, ties by `session_id`; `limit` defaults to 200, at most 500; `next_cursor` is an opaque string, empty on the last page.
- `complete`: whether it can vouch that the window is fully listed (false when its storage was pruned).

`rt.history(rows, params)` does all of that from the rows it is given, so most runtimes write `listHistory: (p) => rt.history(allRows(), p)`. A session listed only here is still read with `items` (node asks the runtimes about a session it does not know); `send` and `watch` may refuse it with `not_found`.

## Content

- **seq**: each session has one monotonically increasing sequence number, starting at 1 (0 means "nothing yet"). An item's seq is the number of the record that produced it; one record can yield several items,
  with ids `<seq>#<index>`. DSH's event seq starts at 0, so it maps to seq + 1. **Ids are unique only within a session**: across sessions, and especially across two branches split from the same session,
  the same id is different content. Anything a client caches by id (render results, parse results) must key on the session too.
- **history**: the identity of the session's content (`AGENTS/protocol/protocol.md` ("Continuity of items")). It changes when content is rewritten (branch, reset), and the App refetches the whole page; it stays the same on pure appends. A batch with a new history doesn't need a larger seq (switching back to a branch with the same count, shorter after a rollback); the SDK pushes it anyway and continues from its `toSeq`.
  An explicit `fromSeq: 0` also resets the cursor, even with the same history; it promises that the batch contains the complete range through `toSeq`. Node and Hub retain the new cursor for reconnects. Catch-up pages report the actual cursor even below `after_seq`. An empty rewind notification retains its positive `from_seq` so clients reload the missing history. Node and Hub pass the known history in internal `session.watch` requests, so a same-length rewrite is reported after reconnect too. An unchanged idle watch sends no empty batch.
- **Refused watches**: a `session.watch` refused with a `code` is the runtime's answer about the session as it is listed. The node asks again once the session's row changes (a new `updated_at` alone is no change), when the runtime connects again, or when someone opens the chat. A watch that fails without a code is asked again at the next `runtime.sessions`.
- **Item kinds** follow what the App already has: `text` (user / assistant), `thinking`, `tool_use` (`tool_name`, `tool_input`, `tool_use_id`), `tool_result`
  (`tool_use_id`, `is_error`), `image` (`lazy: true` placeholder, data via `image`), `notice` (system: interrupt, error, compaction).
- **Tool names match Claude's**: the App draws commands, diffs and files for `Bash`, `Read`, `Edit`, `Write`, `Grep`, `Glob`, `WebFetch`, `WebSearch`, `TodoWrite`,
  and parameter names are Claude's too (`command`, `file_path`, `old_string` / `new_string`, `pattern`). Unrecognized names are shown as is.
- **Length**: in a page, at most 24 KB of text per item and 4 KB of tool output, cut (with the "truncated" note the App recognizes and `full_size`); the full text goes via `item`.
  Tool input objects use `clipInput`, which follows the hub's `clipJSON` in three passes. First keep at most 12 KB per string at any
  depth, including arrays such as MultiEdit's `edits[]`; if the input still exceeds 24 KB, share the remaining budget among strings
  longer than 256 bytes, accounting for JSON escapes and the truncation note. Cuts respect UTF-8 boundaries and the second pass only
  cuts when the string becomes strictly shorter as JSON. A plain ASCII tail of at most the note's encoded size stays whole (37 bytes
  for a three-digit original length); a longer or more heavily escaped tail may be cut.
  If the result is still over budget, a third pass drops tail items from the currently longest arrays (the most retained items,
  preorder breaking ties), then trailing fields from the currently widest objects the same way. Object children use Unicode
  code-point order for removal and preorder ties, matching the hub's UTF-8 byte-wise sort rather than JavaScript's UTF-16 or
  integer-first enumeration order. Surviving array items keep their order; surviving object fields keep each implementation's
  own output order and value types. For every top-level object accepted by the JSON decoder, the final encoded input is at
  most **24,576 bytes**, including the marker: one collision-safe top-level field named `zz_persona_clipped` (suffixed `_2`,
  `_3`, … if needed), whose value is an object of the form `{"note":"Omitted X array items and Y object fields.\n…（已截断，共 N 字节）"}`.
  The note counts direct removals and ends with the usual cut note and the original whole-input byte size. The object wrapper
  is deliberate: old and new clients' "first string argument" subject and summary fallbacks cannot mistake the marker for the
  call's subject. Typed tool projections ignore the unknown root field; generic argument and Raw Input views show it.
  Inputs at or under budget are untouched. Each implementation measures its own wire encoding: both leave `<>&` raw, but
  `JSON.stringify` also leaves U+2028/U+2029 raw while the hub's Go encoder escapes them, so their shares and output bytes can differ.
  Malformed input, trailing JSON and nesting the decoder rejects (deeper than 10,000 levels) pass through unchanged.
  A valid number outside float64 range, such as `1e1000`, is retried with `UseNumber` so its object is still clipped. Top-level
  arrays and other non-object inputs stay unchanged.
- **Only what people need to see**: context injected for the model (time, skill list, system instructions) and internal scheduling events don't become items.

## Interactions

- Three kinds: `question` (`questions[{question, header, options[{label, description}], multi_select}]`; the answer is "question text → option text", multi-select joined with `, `,
  anything not among the options is what the user typed), `plan` (`plan` body; answer `approve` + `feedback`), `permission` (`tool_name`, `tool_input`, `summary`; answer `allow`).
- **Who answers first** (`answerFirst`): `auto` (default) = the phone first if the phone sent this session a message or created it in the last 6 hours, or the local UI isn't open; otherwise the local UI first.
  `phone` / `local` pin one side. "Hand back to computer" on the phone and expiry both return `{dismiss: true}`, and the runtime then hands it to the local UI, so it never ends up unattended on both sides.
  A session the hub started through another runtime counts as phone-driven here too: the node says so with `runtime.driven`.
- **Waiting in its own UI**: while a session waits on the user in the runtime's own dialog, call `rt.waitingOnUser(sessionId)` and the returned
  release when it ends: the session lists as `blocked` meanwhile, as for a card on the phone. A dialog nobody may be looking at (a web page
  with no browser open) must also be withdrawable: pass the turn's abort signal to it, so that an interrupt ends it.
- **Cards belong to the runtime**: node tags cards it asks with `agent` (the Agent the runtime runs, or the one the session's row names) and `agent_label` (its name: the row's own `agent_label` whenever it has one, else the runtime's `name`; a runtime running several Agents under its own id names each in its rows), and the App draws them as "another Agent's card"
  (the same kind as Codex's: "DSH Needs Your Permission", Approve / Deny, `reason` above the command). **Always Approve** only appears when the card has `always_label` (saying exactly what is always approved);
  don't send it if the runtime can't do it. `always_label` itself is just text; "always" is enforced by the runtime (opencode's save rules are narrower than the whole tool).
  If a runtime can't remember session rules itself, it declares `caps.keep_always: true` in hello: only then, when its `permission` card carries `always_label`,
  does node write `always_keys: ["runtime:<runtime id>:tool:<tool_name>"]`; the hub remembers it per session id, and later cards for the same tool in the same session are answered by the hub directly with "allow + always".
  `always_keys` sent by a runtime are always cleared; no key is written for runtimes without `keep_always`, a track, or cards with `fields`. When the runtime runs Claude Code (`agent: "claude"`), cards are drawn as Claude's.
- **The text written on deny**: `Resolution.message`. If the runtime's permission can carry a reason, pass it; otherwise deny first, then steer that sentence into the turn (DSH does this).
- **"Needs you" doesn't mean there's a card**: a session waiting for a person in its local UI reports `blocked`, the phone shows "Needs you", and the hub doesn't read the screen to build a terminal card (never for sessions without terminal capability).
- Use the runtime's own "timed question" if it has one: if the local side times out first, the card on the phone can stay, and a late answer is handed back to the runtime (DSH's `userQuestions.answer`).

## Naming

- `runtime` id: lowercase, `[A-Za-z0-9][A-Za-z0-9_.-]*`; it's also the `space_kind` and the sessions' default `agent`. `name` is what the App calls it (sessions carry `agent_label`).
- If the runtime runs an Agent the App knows (say, a platform running Claude Code), set `agent` to that (`claude`) and the App displays it accordingly; otherwise leave it unset.
- A runtime id can be used by only one process per machine: to run the same program twice on one machine (two DSH profiles), make the id, `name` and `launcher` configurable;
  node rejects a second process with the same id (`runtime_conflict`). If a runtime changes its id but still runs the same kind of Agent, set `agent` to that Agent (a renamed DSH sets `dsh`), and session rows carry `agent_label`.
- Session ids are unique on the machine, at most 128 characters, and can't be paths. `launcher` names shouldn't clash with launchers in `~/.zshrc` (on a clash the shell's wins and the runtime's isn't listed);
  if two runtimes' launchers clash, only the one that connected first provides it.

## Runtimes that run Claude Code (optional)

When a runtime runs Claude Code, its sessions already have a local Claude transcript. If the session row carries
`transcript: <Claude session id>`, node serves the content from that transcript: items, images, watch, `session.info`, sub-Agents, the row's last line and "what it's doing",
with the same parsing and the same look as Claude sessions in herdr; the transcript's own "Not running" row is not listed. The runtime only handles state, sending, cards and modes;
on watch it receives `transcript: true` and only pushes streaming text. Sessions whose transcript hasn't been written yet get content from the runtime as usual,
and node switches over automatically once the file appears. A daemon can't do this (it would read other sessions on the machine).

Three things stay the runtime's word on such a row. Its own `background` list is kept beside the background tasks the transcript shows: work the runtime started for the
session outside Claude Code. If both sources name the same task ID, it counts once and the transcript keeps its richer local details. Its `model` decides the context window when it names a 1M variant (`…[1m]`): Claude Code writes the id without the suffix into the
transcript, and a gateway writes an id of its own, so the transcript alone reads as 200K, or as no window. A window the transcript records itself keeps the transcript's word,
and so does a session answering as another model: after a refusal's fallback, or when the reply came from a Claude model that is not the one the runtime names. And its `title`: where the transcript records no title (a custom or an AI one), node takes a terminal session's title for its first prompt (`title_source: "prompt"`, which Persona's
automatic naming may replace); a runtime's title (a rename in the runtime, one another agent gave) has no known provenance, and nothing replaces it.

**Sessions the runtime stops listing**. A runtime that starts Claude Code's command line itself (a host on the Agent SDKs does not) writes transcripts
that say `sdk-cli`, like a script's one-shot `claude -p` run, and node leaves those out of the sessions not running. While the runtime lists a session, its row is the session.
Once it stops listing it (archived in the runtime), only the transcript is left and nothing in it says whose it was. So the runtime names them: `unlistedTranscripts()` returns
their Claude session ids, it sends them with every list (`unlisted_transcripts` beside `sessions`, the feature `unlisted_transcripts`), and node lists those transcripts as
sessions not running, under the usual limits (7 days, the 80 newest). Name only the user's own sessions: not the ones another session started, not ones the user deleted. At
most 2000 count, the last ones named; a transcript that a row also names is that row. A named transcript is node's from then on, even when the runtime listed it before under
that id: node reads its content, and never calls the runtime about a session it no longer has.

- An empty list says there are none. While the runtime cannot say (it was just started and has not read its archive), `unlistedTranscripts()` returns nothing, the SDK leaves
  the field out, and node keeps what the runtime named before. If the method throws, the list still goes out, with the ones named last.
- After the runtime disconnects, node keeps them for as long as its list of sessions not running goes back (7 days), and with them the runtime's rows that name a transcript
  here: those stay listed under their ids, not running, read from their transcripts, with no controls but reading and sending, until the runtime lists again. A
  message, a rename or closing one is refused as `runtime_away`, nothing sent. So a runtime that restarts does not take its sessions off the list and bring them back, and
  one that stays away (its program stopped) leaves its Claude conversations readable meanwhile. Rows that name no transcript here
  leave with it. Node remembers none of this across its own restart.
- Name only a session whose id is its transcript's. Node lists a named transcript under the transcript's id, so a session the runtime lists under an id of its own (a session
  Persona started before Claude Code had a session id) would come back under another id once archived, and everything Persona keeps under
  its id (a to-do's link, a pin, an archive mark, its read state) would be left behind. Keep listing such a session yourself instead: an `offline` row under the same
  id, with `transcript`, bounded like node's own list. Node reads its content from the transcript and lists
  no second row for it, as for any row naming a transcript, so this needs nothing new from node. A message to it reaches the runtime, which continues it under that id.
- A row under an id of its own also names, for the manager, the other ids its conversation went by: node puts the transcript and the sessions it was forked from (each
  transcript's first record names its source in `forkedFrom`) in the row's `aliases`, lists none of them beside it, and the manager shows no archive record under one
  (`AGENTS/protocol/protocol.md` "Agent session archives").

## Runtimes that run Codex (optional)

The managed adapter projects `item/tool/requestUserInput` as a question card and maps the answers back to the native question IDs. A nonblocking request keeps its JSON-RPC reply channel. An `item/completed` agent message with `delivery: "async"` and questions instead receives a correlated message on the same thread. This card survives the end of the turn. A plain text reply stays text. A supervised worker's settled turn wakes its reviewer immediately, including during a scheduled progress check.

Secret requests use protected fields. Permissions, terminal dialogs, plans and MCP forms or links require owner action. Unsupported proprietary verification challenges are declined.


When a runtime runs Codex itself, each of its sessions is also a Codex thread with a rollout on this computer, which node finds on its own and would list a second
time as Codex history. If the session row carries `codex_thread: <thread id>` (the feature `codex_thread`), node lists the chat once, as the runtime's session: the
thread's history row is not listed, and the thread's own sub-Agents (Codex thread spawns) carry the runtime's session as `parent_session_id` and sit in its space. Content,
sending and state stay the runtime's. When two rows name one thread, the one that is not `offline` counts, then the one used last. A thread is matched by its id, in whichever
Codex home its rollout is. A daemon can't do this: its threads are on another computer.

While the runtime's session is `offline`, another program may take the thread up (the Codex App runs it, a shared app-server has it loaded). That program's row is then listed
as well, with the thread's sub-Agents under it, so a message from the phone goes where the thread is open. Once the runtime's session runs again, the chat is that session alone.

## Runtimes that run Antigravity CLI

The Go node drives Antigravity through the Agent Client Protocol (ACP). Each managed session runs its own
`agy acp` server through the session's launcher, and the node speaks ACP over the server's standard input and
output. Main conversations and managed workers use `agy-<uuid>` identifiers, where the UUID is the CLI's
conversation ID. Each server has a private profile: an isolated MCP configuration with one Persona server, an
isolated MCP cache, and its own copy of the account's Antigravity settings with the session's tool permission
preset and checkpoint window. The servers share one store of native conversation files, so a later server
resumes a conversation with `session/resume`. New sessions and their forks are in Persona's store,
`agy-language-server/history` in the node's data directory. A conversation of the terminal CLI that is resumed
stays in the CLI's, under `$ANTIGRAVITY_CLI_CONFIG_DIR` or `~/.gemini/antigravity-cli`. The node reads, resumes
and annotates a conversation in the store that has its transcript, else in the one that has its database, and in
Persona's of two alike. A folder of its name proves nothing: only its own server sees Persona's store at
`~/.gemini/antigravity-cli/brain/<id>/`, so an Agent that is told to leave a file there makes that folder in
the CLI's. Before the model's next reply in a resumed conversation, agy adds a notice that background
tasks stopped, and the model sometimes acknowledges such a notice in a reply of its own. On Linux, each server runs in its own user and mount namespace. It bind-mounts the session's MCP
configuration, and a private data directory over the CLI's. The private directory links the shared transcripts,
conversation databases, annotations and presence locks, and keeps the server's settings, caches, state and
conversation summaries to itself. A CLI that sees another process's running conversation in shared summaries
resumes it as interrupted when it starts, so a starting server never takes over a live conversation. Commands
inherit the node's account home, tool path and XDG directories. On macOS, the server preserves the node's tool path and links the
account's Antigravity installation, Git, SSH and Persona settings into the private profile. A server runs in
its own process session and ends with the runtime host. The runtime host also stops any older Antigravity
hosts that earlier Persona versions left running.

The Persona MCP server starts with the session's tool ticket. The gateway marks selected declarations for immediate
loading with `antigravity/alwaysLoad`, within a 22,400-byte budget, taken in the order the manager ranks them
(`core_rank`, the role's floor first). Authorized tools that are deferred or do not fit stay available through
`persona_call` (discovery, loading, and invocation), while `tool_info(name, topic?)` serves full schemas, core guides,
and level-2 reference topics for all authorized eager and lazy tools. `persona_call`'s description names what did not
fit when it was first declared and then stays as it is, so a later change does not break the conversation's cached
prompt.
Before a managed session's first input, the controller restarts its server when the session's binding grants a catalog
other than the one the server listed. A conversation whose session has A2A tools opens with Persona's routing rule appended
to its system prompt.

ACP `session/update` notifications carry live replies, thoughts, tool calls, context usage and title changes.
The native export in `brain/<uuid>/.system_generated/logs/` supplies the canonical transcript, including
exported tool results and media. The controller numbers each turn by the input step that the export records
for its prompt. Live replies start at that boundary, so the subscription's historical tail stays with its
original messages. The Node follows directory notifications and reads newly written bytes from the last
complete record. It retries the watch and checks the byte tail at a slower interval when notifications are
unavailable. When the compact export lands first, matching full steps replace it as they arrive. Native step
identity keeps messages, thoughts, tools and child work in order. When agy prints a failure notice instead of
a reply (text starting with `⚠` and a prompt result without usage), the controller reports it as the turn's
error, classified as a quota, permanent or transient failure, and does not show it as reply text.

Work that agy starts on its own, after a timer fires, a background command ends or a message from another of
its conversations arrives, is a turn of the session: `working` with a `turn_phase`, marked `woke_by_task`. No
prompt's reply ends it, so it ends once a model step's usage has arrived, no call runs in front of the agent, no
subagent works, no card waits and three seconds pass without more (ten after a step that wrote no words, from which
agy goes on seconds later). The reply agy gives a prompt it held open for
that work ends it too, and ten minutes without a message, with nothing running in front of the agent, end it
with a line in the node's log. A message sent meanwhile takes the work into its own turn. After a Stop, what the
CLI still says starts nothing until the next message.

Persona registers its gateway for Antigravity CLI sessions opened in herdr.
`personad node doctor --fix` repairs that registration. Reopen an existing CLI pane if it cached an earlier
tool list. The gateway and `personad tool a2a_create` identify the caller through the foreground job. The
composer lists workspace workflows and skills. Interactive terminal commands such as `/artifact` stay in herdr.
A verified terminal pane accepts messages through herdr while it holds its conversation. After it closes,
the controller can resume the same conversation under its existing Persona ID. The history list can page past
the recent inventory and retains archived conversations for restoration. Discovery uses the CLI's read-only
SQLite summary catalog when available, or its metadata catalog if it has no summary database. An untracked
conversation needs a real workspace and evidence of top-level input. Orphaned logs, empty slots, model-run
probes, and child conversations stay out of the inventory. A managed server can use the presence lock it holds
for its own conversation.

Messages sent while a managed turn is active enter a persistent FIFO. The owner can edit or reorder the queue,
or ask to interrupt the current turn and send the next message. A queued message retries briefly after a
confirmed refusal. When delivery is uncertain, the queue shows the failure and waits for the owner to inspect
the transcript. Model changes are saved for the next turn.
A managed binding selects the `contextWindow` preset (`256K`, `512K` or `900K`) and the
`AGY_CLI_AUTO_COMPACT_OVERRIDE` trigger independently. An omitted field stays with its native
default. The model can reserve output space, so check the reported window after launch.
Without an explicit policy, the existing window setting selects the smallest preset large enough
for it and supplies the checkpoint override. Changes take effect at a safe server boundary.
ACP reports occupancy and capacity. A checkpoint advances the observation cycle. Neither a preset
nor the requested override proves the runtime's automatic trigger.

Permission requests (`session/request_permission`) and question forms (`elicitation/create`) go through
Persona's interaction protocol, and the owner's answer returns to agy. In default mode the owner decides each
request, and bypass mode allows them. agy ends the turn when a request is declined. In plan mode the server's
settings send every tool for review, its system prompt tells the model that it can only plan, and the
controller refuses commands and file changes. Reads and searches inside the workspace, compared by resolved
path, are allowed, and other requests go to the owner. Entering plan mode takes effect when the next idle turn
restarts the server read-only and resumes the conversation, and the session stays in plan mode. A server
whose background tasks, sub-Agents or timers still run is kept until they finish, and plan mode's refusals
apply on it meanwhile. A server stops by closing its input and is killed when it has not exited within three
seconds. Its background tasks and sub-Agents end with it and show as cancelled. Before a turn whose model
differs from the conversation's, the controller selects agy's model variant, which includes its thinking level,
with `session/set_model`. An explicitly requested model catalog comes from the catalog the last server
reported, without opening a conversation.
An idle conversation without running sub-Agents can be forked from its latest reply: `session/fork` copies it
into a new session, which runs on a server of its own. ACP has no rewind, so agy rows declare `rewind: false`.
Subscription quota windows are sampled through the owner's Antigravity launcher via `agy usage --json` on demand
when `usage.windows` is queried and after Antigravity turns complete, cached locally under `runtime:agy` without
running a background language server.

## Sub-Agents and background tasks (optional)

When an Agent hands work off and ends the turn (background sub-Agents, workflows, commands running in the background), the session is "done" after the turn while the work isn't. The runtime reports them on the session row,
with the same fields as Claude sessions (`Session.subagents` / `background` in `AGENTS/protocol/protocol.md`), which the App and hub already understand:

- `subagents`: `[{id, description, type, running, tool_use_id, started_at, updated_at, last_text}]`. `id` is the sub-Agent's id in the runtime (same character set);
  **its content is read by session id `<session>@<id>`**: node routes `session.items` / `item` / `image` / `watch` for that id to the runtime owning the parent session,
  and the runtime also uses that id when pushing `session.items` / `session.delta`; node always rewrites `session_id` to `<session>@<id>`, whatever the runtime writes.
  `tool_use_id` is the tool call that started it, and the App opens it from that call (the call name must map to `Agent`, parameters `{description, prompt}`). Sub-Agents aren't listed as separate sessions.
- `background`: tasks still running that will come back after the turn ends, `[{id, kind, description, command, started_at}]`; `kind` is `shell` (`command` is the command) or `agent`.
  `output_file` is a local file; runtimes don't provide it (node clears it). Foreground calls that are waiting for their result don't count.
- While any are running, the session counts as Working, and the hub's "done" push waits until they finish and the turn in which the session is woken up ends. Re-push `runtime.sessions` when they start and end.
- At most 50 sub-Agents and 50 background tasks per row, text cut to 500 characters; invalid ids are dropped. A daemon's sub-Agent ids are prefixed the same way: `<daemon>.<session>@<id>`.
- Controls such as messaging or renaming a sub-Agent: if the runtime doesn't support them, it returns `unsupported` (DSH doesn't: sub-Agents are managed by the parent session).
- **A session of its own that another session started** is not a `subagents` entry: it is opened, sent to and can need the user
  like any session. List it as its own row with `is_subagent: true` and `parent_session_id: <the starting session's id>`; node fills in `root_session_id`, and a daemon's
  parent ids get the daemon's prefix like its session ids. The hub sends no "done" push for it and holds its parent's while it runs or has background work. It is its parent's
  subtask: an App that folds subtasks lists it under its parent, and the fleet counts (the Persona Link summary) count the parent, not it.
  - While its `status` is `blocked` (it waits for the user) node lists it without its parent, so it is a row of its own in every App that folds subtasks by those fields: it
    shows it and counts it under Needs you, whatever it folds. Node names the parent in `asking_parent_session_id` meanwhile, so the Apps that show children as cards in
    their parent's chat keep it there (`AGENTS/protocol/protocol.md` ("Session hierarchy")). It is listed under its parent again once it was answered.
  - List every session between a listed one and the session the line starts at: a row whose parent is not listed hangs nowhere.
  - Give the parent's row a `background` entry of kind `agent` for each one that has not finished (running, or waiting for an answer), so the parent reads Working until they
    report back. A parent that is `offline` meanwhile is left out of lists of what runs, and its subtasks with it: do not list it as `offline` while they run.

## Acceptance

A connected runtime must pass these:

- [ ] After connecting, its launcher (if any) is in `launchers.list`, and its sessions appear in `sessions.list` with `agent`, `agent_label`, `space_kind`, `source_kind: "runtime"` and `capabilities`, and no `pane_id`
- [ ] Create from the phone, send messages (resending the same `client_msg_id` gets in only once), interrupt
- [ ] Content: the person's messages, thinking, replies, tool calls and results are all there; paging back from the end and catching up both work
- [ ] Every batch watch pushes continues the previous one (`from_seq` = the previous batch's `to_seq`)
- [ ] Streaming output
- [ ] Permissions / questions / plans reach the phone and answers get back to the Agent; when the phone hands it back, the local UI pops up as usual
- [ ] Terminal-type calls return `unsupported`; after the runtime exits, its sessions disappear from the list
- [ ] (With sub-Agents / background tasks) when the turn ends while they're still running, the session row's `subagents` / `background` list them; `<session>@<sub-Agent>` can page and watch; when they're done, the row says so

## Assistant (optional)

A runtime can be the backend of the "Persona" tab's assistant, Lark `/agent`, and scheduled tasks (all of which go through node's `assistant.send`), alongside Claude Code and Codex:
`createRuntime(…, {assistant: true})` (the driver must have `start` and `send`) declares `caps.assistant` in hello; its launcher in `launchers.list` then carries
`assistant: true`, the manager's list for the main chat (`?purpose=assistant`) includes it, and the hub accepts it as `assistant.launcher`. The assistant layer stays in node
(`server/internal/node/assistant_runtime.go`, which names no runtime in code): chat state, one-off context, permission mode, shared memory,
Lark tokens and gates. node drives it with calls the protocol already has:

| node sends | With (all optional fields; runtimes that don't declare `caps.assistant` never receive them) |
| --- | --- |
| `session.start {cwd, assistant: true}` | Start a chat in the assistant directory, which contains the shared `AGENTS.md`, its one-line `CLAUDE.md` import and `.agents/skills/`. The first message follows via `session.send`. Report this `cwd` throughout the session so the hub can place assistant and track chats. |
| `session.send {session_id, text, images, client_msg_id, assistant: true, context, mode, memory_dir}` | Give the model `context` before the user's text and hide it from the chat. Context carries recovery, rule notices and view feedback when due. The first message also maps installed gated CLI commands to their tools. A standalone slash command in an existing chat defers notices and recovery to the next message. Apply Persona's permission `mode` and use `memory_dir` for on-demand reads and writes. Put `client_msg_id` on the message item when the request includes it. See “Matching pending messages” in [the protocol](../protocol/protocol.md). |
| `session.interrupt` | Stop on the phone; closing the assistant chat = stopping the running turn, the chat stays in the runtime |

For sessions it starts, the node restores persisted ownership and launcher metadata before publishing runtime rows.
The original assistant or health directory identifies the conversation after rediscovery and reconnects. Runtime
status, model, permissions and capabilities continue to describe the running session.

For shell calls to `personad tool --cli`, a runtime reports the process with `runtime.assistant_pid`.
Report a dedicated local worker for each assistant conversation and pass `0` when that worker is dropped. Never report
the main runtime process or a worker shared with ordinary Agent sessions. The node checks the session's ownership and
assistant status, and verifies the worker is a strict process descendant of the connected runtime. It derives the
caller's session from the worker's process tree, not from the CLI request.

A runtime that declares `caps.assistant` must:

1. For **assistant chats** (started with `assistant: true`, or whose directory is the assistant directory), always send permissions and questions to the phone first (when there's a hub), regardless of whether the local UI is open.
2. Attach the tools from `mcp.tools {assistant: true}` to the model (the phone's and mail's, plus assistant-only ones like `schedule_followup` and `todo_list` and the tools declared by extension command gates);
   assistant-only tools go only to assistant chats, called as `mcp.call {…, assistant: true}`. node treats a call as the assistant's only when "this runtime declared the assistant, the session is its, and it's an assistant chat";
   otherwise as a regular tool (with no assistant-only tools).
   A runtime that gives an assistant chat Persona's MCP server instead (`personad mcp` with `PERSONA_ASSISTANT=1` and the chat's `PERSONA_SESSION_ID`)
   must start that server in its own process tree: node takes the server's word only from a descendant of the process connected to its runtime socket with `caps.assistant` (`node/clicall.go` `mcpAssistantOf`),
   and only for a session id of the runtime's own shape (not empty, not a Claude or Codex uuid) that, once the runtime lists it, is this runtime's assistant chat.
3. Lark always goes through tools declared by extension command gates (`proto.CommandGate.Tool`): node first passes the Lark gate (reads allowed, writes others will see confirmed on the phone, configured rules deny), then runs
   the skill's script on node; credentials live only in node's proxy, never in the runtime. The tools carry `shell` (the command name and the skill script's path); when the runtime sees them in the assistant chat's shell
   it blocks them and says which tool to use (DSH's `onPreExecute`).
4. Give `context` to the model before the user's text and keep it hidden in chat. Context quoted from the phone has attributes and is shown as usual.
5. Set its own permissions per `mode` (plan = read-only); changes inside `memory_dir` aren't asked about outside plan mode.

The assistant launcher's entry in `launchers` may also carry `assistant_for`: the name of an Agent launcher on the same computer that runs the same agent with the same
account but can't run the assistant itself. The person setting the runtime up
declares it; nothing guesses it from names. `launchers.list` passes it on only for the launcher that runs the assistant, and the main chat's picker then points that
launcher at this one. Nothing is ever run on one in place of the other.

Model and reasoning effort are up to the runtime (DSH picks them in its Web GUI); Persona's model config doesn't pick a specific model for such launchers. It is covered end to end in `integrations/dsh/e2e/assistant.mjs`.

## Existing runtimes

| Runtime | Where |
| --- | --- |
| Antigravity CLI (`agy`) | The Go node runs one `agy acp` server per managed session and drives it over ACP. Each server has its own MCP configuration and settings and shares native conversation history. Persona observes manually opened terminal sessions through the native transcript reader. |

### Runtime token usage

For an agent without local token records, call `rt.usage({session_id, ts, model, request_id?, input, output, cache_read, cache_write, reasoning?})` once per completed model request. `ts` is an RFC3339 timestamp; counts are nonnegative safe integers. Input excludes cache reads and writes; output already includes reasoning. Reasoning is an optional part of output, never added again. All-zero reports are ignored.

The node advertises `usage` in hello features. The SDK returns false while disconnected, without a hub or with an older node; it does not queue or replay reports. A true result means the event was written, not acknowledged or durably saved. Reports can be lost during a reconnect, node restart or storage failure; there is no backfill. Upgrade the Hub storage support before using the new node feature.

Only currently listed, owned sessions count. The row's agent must match the runtime's registered default agent or an advertised launcher agent. The node supplies the recorded launcher name. Claude Code, Codex, pi, omp and opencode remain metered from their local records. For other agents, a nonempty request ID deduplicates within one runtime connection and session for 30 minutes. Without an ID each report counts. The cache retains at most 65,536 request IDs and evicts its oldest entry when full. Reports outside the last 26 hours of minute buckets, more than a minute in the future, or with any token count over 1,000,000,000 are rejected. The file meter's 10-second tick sends the buffered per-minute totals. The manager restores persisted runtime minute buckets at startup.

Daemon links allow the same event and prefix its session ID as usual. Runtime usage goes to the same token totals and agent buckets as file usage. It is added, rather than replacing a minute's total, and full file scans preserve these unreconstructable buckets.

### Runtime subscription usage windows

A runtime with read-only access to a subscription's rate-limit windows calls `rt.usageWindows({provider, name, plan?, sampled_at, windows})`. Each window is `{label, window_minutes, used_percent, resets_at?, model?}`; timestamps are RFC3339, lengths are positive safe-integer minutes, percentages are finite numbers from 0 through 100, and one report has at most 32 windows. It is separate from the per-request token counts above. The `usage.windows` event may also carry `launchers`, the one launcher whose agents saw the account (at most 64 bytes, no control characters or surrounding spaces): a runtime that starts agents through several launchers, each possibly signed in to an account of its own, sends it so every launcher keeps its own sample. Any other `launchers` value rejects the report; the SDK's `rt.usageWindows` does not send it.

The built-in Claude companion and Assistant read Claude Code's live stream under the selected launcher.
A `rate_limit_event` supplies `rate_limit_info.unifiedWindows` or a single `rateLimitType` with
`utilization` (a fraction) and `resetsAt`. An Assistant message from an explicit `/usage` command can
supply `usage_report.rate_limits.limits` instead. Its `percent` is already on a 0–100 scale. Only
`weekly_scoped` rows with a model display name and explicit model meters identify a model allowance.
Running a model alone does not imply that it has a separate quota.

For an interactive wrapper outside the companion, have its status-line command save
`{"launcher":"work","rate_limits":...}` to `usage/claude-work.json` under the node state directory.
Keep a separate `claude*.json` file and a distinct launcher name for each profile, including profiles
selected via `CLAUDE_CONFIG_DIR`. The launcher is optional for existing files. A wrapper with a structured
usage report can instead write `{"launcher":"work","usage_report":{"rate_limits":{"limits":[...]}}}`.
Write only quota fields, replace the file atomically on a successful reading and preserve the existing
status-line output. File modification time is the sample time. A missing reading is unknown, never zero.

The sidebar lists shared subscriptions under every reporting computer with a single pin. The displayed
remaining percentage is 100 minus the window's used percentage. Sources with conflicting plan resets
stay separate, even if one reset matches. Without a subscription ID, matching resets are a heuristic.

The node advertises `usage_windows` only to runtimes on the local socket, not to daemons (their accounts must not be attributed to the node's machine). The SDK returns false while disconnected or with an older node and does not queue reports. A connected hub is not required because the node stores the snapshot locally. Reports replace the source named by the runtime id (and the launcher, when one is named), so a companion restart does not duplicate its account. A report marked `partial` leaves the windows it does not mention in place. An older sample cannot replace a newer one; a valid empty `windows` array explicitly clears the source. The machine's existing `usage_windows` off switch rejects these reports too.

The node stores the latest accepted runtime reports and active CLI events under
`usage/node-cache.json` in its state directory. A restart preserves their timestamps and three-day retention.
A usage-window request also reads local Codex rollouts and Claude status-line files. Collection uses physical
paths to collapse symlink aliases. Reading usage windows opens no login or token file. The only agent command it runs is `agy usage --json`.

### Shared runtime behavior

A verified owner message in a live Claude Code or Codex Assistant chat can get one continuation after a confirmed
transient HTTP 5xx. The node uses the original process and drops the continuation if the connection ends.

When two runtimes list the same session (pi's companion lists it from disk while pi-web or a pi terminal is running it), node makes the one running it responsible (ones listing it as `offline` go after),
and on a tie the newer connection wins. Listing a session as `offline` tells node "I can open it, but it isn't running here".

Paging uses the SDK's `page(items, params, {history, toSeq})`: the runtime just needs its items sorted by seq.

A runtime that depends on a new node capability uses `createRuntime(…, {requires: ['prefer_running']})`: with an old node that doesn't support it, it doesn't connect (logs one line),
and retries when the socket file is replaced (the resident node restarted, e.g. after an upgrade) or after 10 minutes; `rt.nodeHas(feature)` checks the current node. Sessions started via node that run elsewhere (pi's companion creating one in pi-web) are reported as `offline`,
and `session.start` returns the row of the runtime actually running it.

**An Agent in a host paired with a runtime plugin** (pi and its family, omp, opencode): panes, state and terminal belong to the host (herdr), chat and control to the runtime. When the runtime's session row has the same `session_id` as the session id the host reports,
node merges the two rows into one (`mergePiRow`, `mergeOpencodeRow`: title, last line, model, context usage and revision come from the runtime, state from the host, and the runtime saying `blocked` counts as "Needs you").
Without the runtime, the row is terminal-only: the chat is a single note and sending is refused (`terminalOnly`, `server/internal/node/otheragent.go`). Agents herdr reports that Persona has no way to read are listed as terminal-only rows too.
Don't put host pane information in the runtime id: panes are matched on node's side, and `pane_id` in a runtime row is only an optional hint.

