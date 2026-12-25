# Connector protocol (v2)

The protocol between hub and a connector running as its own program. Every connector program follows it. Program side the Go SDK (`sdk/go/ext`, below), hub side `server/internal/connector/proc`, conformance tests server/internal/connector/conformance; `server/internal/connector/serve` has the method names and types both sides use, and a runner only the conformance kit and tests start.

**This is the connector namespace of the process-extension protocol.** Connector program is an extension contributing connectors. Hub opens via initialize; prefix every method below with `connector.` (status → `connector.status`), add contribution (connector ID) to params. All other params, results, requirements unchanged. Program-to-hub `secrets.*` and changed also prefixed with contribution. Process startup / stop / restart, config and user secrets are extension-platform responsibilities (`server/internal/extmgr`).

**The schema**: every call, event and answer below is described in `schema/extension/connector.schema.json` (with its
calls in `x-methods` / `x-events`), and the
SDKs' types are generated from it (`sdk/go/wire`, `sdk/ts/src/wire.ts`). A program can be written from the schema and
the SDK alone: `ext.Methods` answers the connector namespace with typed methods, `ext.Hub` has the program's calls,
and `exttest.CheckConnectors` / `exttest.Start` hold it to the protocol against a fake hub. The conformance checks
below hold every message both ways to the schema, and `server/internal/extension/conformance/plugin_schema_test.go`
holds the schema to the server's Go types (AGENTS/contracts/extension.md, "Plugin-side schemas and calls").

`connector/serve` accepts process-extension initialize + `connector.*` (the hub uses only this), and the standalone init + unprefixed methods below. The standalone handshake remains in two places: the conformance kit (`conformance.Check` runs both handshakes) and `connector/proc`'s `Config.Path`, which only proc's own tests use. Go programs use the SDK (`ext.Serve` / `ext.Main` with `ext.Methods`), whose `ext.Init` carries the config, the declared user secrets and the data directory.

## Transport

- One JSON per line (`internal/rpc`, same as hub↔node):
  - Request `{"id":"h1","method":"status","params":{}}`
  - Response `{"id":"h1","result":{…}}` or `{"id":"h1","error":{"message":"…","code":"…"}}`
  - One-way event `{"event":"changed","params":{"scope":"inbox"}}`
- Stdin / stdout only currently: hub starts program; program reads stdin / writes stdout. Stderr logs collected by hub, **no body text, numbers, tokens**. Program exits when hub closes stdin.
- Snake_case fields, RFC 3339 timestamps, absent fields optional.

## Handshake

1. Hub sends init: `{"protocol": 2, "config": {…}}`. Config is connector's section of the manager's manager.json, possibly augmented at runtime, e.g. timezone.
2. Program returns manifest:

   ```json
   {"protocol": 2, "id": "example", "name": "Example", "capabilities": ["status", "tools", "actions", "inbox", "login"],
    "hosts": ["example.com"], "agent_tools": ["example_read"], "unlisted": ["example_send"], "poll_seconds": 600, "kinds": ["dm", "mention"]}
   ```

   - Protocol mismatch: program `wrong_protocol` error, or hub stops mismatched manifest and explains on settings page.
   - ID must match hub registration.
3. Hub has static manifest independent of program running, so disabled connectors expose capabilities / login. Mismatch logs and hub manifest wins.

Manifest fields:

| Field | Meaning |
| --- | --- |
| capabilities | status, tools, actions (writes below), events, inbox, login, options, threads (an Inbox thread opens as a chat page), snapshot (unread chats and today's meetings for Today and the Feishu workbench), group (Inbox event grouping, requires inbox, “Event grouping” below), meta (connector tracks each event metadata; hub calls `group.append`, requires group / `meta_description`), fallback (every Inbox item promises `extra.rule_tier`, no method, requires inbox), machines (depends on user's computer; `machines.online` on connection), recall (can take back what it sent: the hub calls `recall.can` / `recall.do` below, or legacy `recall` for an older program, only once the user agreed; shown at install), `catalog` (subscribable read-only sources, "Source catalog" below). Hub calls only declared capabilities |
| hosts | Link hostnames the connector recognizes |
| `agent_tools` | Tools exposed to coding Agents, name globs; omitted means assistant only |
| unlisted | Tools / writes excluded from model tool list, name globs; connector's frontend calls by name, e.g. a connector's own CLI. Not permissions: direct calls still work, writes still gated, Agent access still `agent_tools` |
| `confirm_always` | Optional write-name globs always requiring confirmation. Matching `connector_gate` allow, including *, clamped to confirm; deny unchanged. The user's own Send via `Registry.Run` bypasses the gate, unaffected. Optional field, no version change |
| kinds | Inbox item kinds; undeclared kind logs |
| `meta_description` | Required iff meta declared; describes every event-meta field, inserted verbatim into association prompt, max 4000 characters |
| cli | Connector CLI name on assistant PATH, lowercase letters / digits / hyphens, e.g. tg; “Command line” below; omit if absent |

## Hub calls the program

| Method | Parameters → result | Notes |
| --- | --- | --- |
| `status` | `{}` → `{state, account?, via?, error?, guide?, guide_url?, missing_scopes?, last_sync?, last_event?}` | Memory-only, no network; hub polls every 30 seconds. `guide_url` is an optional page the web app may open for a fix (for example an Open Platform permission page); `missing_scopes` names permissions when the connector can identify them. State ok / `not_configured` / `not_signed_in` / `no_permission` / `rate_limited` / error |
| `catalog.list` | `{}` → `{sources: [...]}` | Optional `catalog`: source/tool metadata and recipes; validated without executing tools ("Source catalog" below) |
| `catalog.call` | `{source, tool, args?}` → `{text}` | Current catalog only; non-read-only or missing tools answer `not_read_only`; args is an object, default `{}` |
| `tools.list` | `{}` → `{tools: [{name, description, input_schema}]}` | Read-only tools, names prefixed `<id>_` |
| `tools.call` | `{name, args}` → `{text, images?}` | `images` (optional): pictures for the model after the text, `[{mime, data, caption?}]`; only on a hub whose `initialize` lists `tool_images`. See "Pictures in a tool's answer" below |
| `thread.page` | `{thread, before?, limit}` → `{chat, messages, before?}` | One Inbox thread page, oldest first; empty before means latest, earlier pages use returned cursor; limit max 50. Fields in `connector/threads.go`: `ThreadChat` / `ThreadMessage` / `ThreadMedia`… `chat.reply` is reply action with `{chat, text, reply_to}` |
| `thread.media` | `{ref}` → `{mime, data}` | Base64 avatar / media bytes, max 4 MB. Ref immutable; hub persists, web app caches forever. Changing avatars include version in ref |
| `actions.list` | `{}` → `{tools: [{name, description, input_schema}]}` | Writes, `<id>_` prefix |
| `actions.describe` | `{name, args}` → `{action: {name, visible}, summary}` | Confirmation card action / full content; visible = audience. No network. Error means invalid args, returned to caller without card |
| `actions.do` | `{name, args, request_id}` → `{text, message_ref?}` | **Only after hub gate allows**; args identical to card. Hub-generated `request_id` executes once; duplicates return first result (the `message_ref` too). Hub never resends after timeout. `message_ref` is the id, on the other side, of the message the write made, when the service gave one: the hub trims it and keeps it as the sent-as-user ledger row's `message_ref` (one longer than 200 characters is dropped, not cut) (the sent-as-user ledger). Optional and additive (no version change): a program that leaves it out is recorded all the same, a hub that does not know it ignores it. `tools.call` has the same result type and ignores it |
| `recall` (legacy) | `{action, message_ref, target?, at?}` → `{recalled}` | Only for a connector that declares `recall`, and **only once the user agreed on their own device**: the program never starts one (a `recall` the program sends the hub is `unknown method`). The params are the sent-as-user ledger row's, none of what the message said: `action` (the tool's name, `sent.record`, or `METHOD /path` for a write the node's gate forwarded), `message_ref` (never empty), `target` (the row's, as kept), `at` (when the row was written, RFC 3339). Answer `{"recalled": true}` only when the service confirms the message is no longer there (one that was already gone included; a repeat after success is a success too): `{}`, `false` and anything undecodable are taken as not knowing. Errors: `not_recallable` (it cannot, nothing was sent), `not_signed_in` / `offline` / `rate_limited` (it cannot act now), `recall_unknown` (it may have gone through), a program that does not have the method answers `unknown_method`, and `unknown_method` and `no_capability` count as `not_recallable` to the hub; any other error is the service refusing, in one sentence (the hub keeps the first line, 200 characters). The hub gives the call 30 seconds, then counts it as not known. `message_ref` of a write is `actions.do`'s answer or `sent.record`'s |
| `recall.can` | `{action, age_seconds}` → `{can}` | Current protocol's read-only, memory-only preflight, for a connector that declares `recall`. The hub asks it immediately before execution, not for every row of a ledger page. `age_seconds` is the sent row's age, clamped at zero for a future timestamp (0 to 100 years). `can:false` stops before any write and is `not_recallable`. An older program's `unknown_method` / `no_capability` makes the hub use legacy `recall`; any other failure is final and no write is tried |
| `recall.do` | `{request_id, action, message_ref, target?, at?}` → `{status, error?}` | Current protocol's write, **only once the user agreed on their own device**; the program never starts one. `request_id` is the hub's stable opaque id for this connector and external message (not the ledger row id). The other fields keep legacy recall's meaning, including `at` for the connector's own time limit; no message text, origin, approval record, account or credential is sent. `status` is `done`, `already_recalled`, `not_recallable`, `unavailable`, `refused` or `unknown`. Only the first two confirm the message is gone; an empty or unrecognized status, malformed answer or lost response is `unknown`, never success. `error` is one sentence for people, without secrets or message text. One request id shares an in-flight operation and replays a confirmed `done` / `already_recalled`; failure and unknown outcomes are not cached after current waiters finish, so the user's explicit later retry is allowed. A program that answers `can` but lacks `do` is `not_recallable`: the hub does not send a second kind of write through legacy recall |
| `inbox.collect` | `{}` → `{things: [InboxThing]}` | Memory-only |
| `inbox.reply` | `{thread, item_id?, last?, text, client_id?, changes?}` → `{}` | User pressed Send, itself confirmation. The web app's `client_id` ensures one send on retry, connector derives if absent. `changes: [{ref, field, value}]` updates document-row status before sending the optional reply text |
| `snapshot.get` | `{tz?}` → `{chats?: {at_me: [{name, unread, preview?}], other: [{name, unread}]}, meetings?: [{start, end, title}]}` | Snapshot declared only. Current connector state for Today and the Feishu workbench: unread chats awaiting user, mentions include latest-text prefix; today's meetings in tz, not ended / declined, start order. Fast: hub waits max 3 seconds, omits on timeout. Unknown portions omitted |
| `group.tool` | `{thread, name, args}` → any JSON | Group declared only, optional `unknown_method` tells model unavailable. Association model can inspect thread: `messages_before` {message,n}, n≤30; `messages_around` {message,n}, n before / after; search {query,n} matching thread messages. Each id / time / sender / truncated body. Raw result to model, remove avatar / media, truncate >8 KB; errors `{"error": …}` |
| `group.append` | `{thread, event, meta, messages, continues?}` → `InboxThing` | Meta declared only, append to one event. Existing event ID / current meta; new event empty ID / null meta, continues refers to previous done event. The hub may also append to an already handled event using its event ID and current meta; the connector appends normally. Return full item with ID / updated meta (“Event grouping”). Hub retries may repeat; deduplicate by message ID |
| `group.fallback` | `{thread, batch, events: [{id, meta, done}]}` → `{assign: [{message, event}], new: [{key, messages, rule_tier, title}]}` | Optional `unknown_method` leaves unclassifiable batch pending next round, like no-fallback Inbox items. On model failure / invalid result, program groups structurally by replies / quotes, topics, same-sender bursts, time gaps. Assign any supplied event; assigning a done event reopens it, and only a hub declaring `inbox_group_state` guarantees accepting such an assignment; new creates events; each new message exactly once |
| `login.step` | `{step, values}` → `Prompt` | Stepwise login, empty step starts over |
| `logout` | `{}` → `{}` | |
| `options.get` | `{}` → `{options}` | Options declared: connector's editable JSON settings, e.g. GitHub CI failure types / muted repos. Hub exposes in `GET /api/v1/connectors` |
| `options.set` | `{options}` → `{}` | Options declared; user changed settings. Error rejects, hub does not store. Hub stores accepted values and restores **after every program start** before `options.get` |
| `inbox.settle` | `{threads}` → `{settled: {thread: reason}}` | Settle declared; which still-open hub items are ended under current rules, e.g. older rules / no longer collected thread; hub marks done |
| `machines.online` | `{machine}` → `{}` | Machines declared; user's computer just connected, allowing token-on-computer connector retry. Hub does not await reply |
| `auth.get` / `auth.set` | `{}` / `{source, machine?, machine_name?}` → `{source, machine?, scopes?, scopes_known}` | User chooses auth source, hub stores (currently GitHub only: machine gh login / device-code login). `auth.set` **after each startup** and user change; program does not persist. Scopes present only if GitHub reports token permissions |


Taking back a sent message: a connector that declares the capability `recall` is a `connector.Recaller` to the hub (`connector.RecallerOf`; one that does not is never offered a recall), and the hub asks it with `recall.can` / `recall.do` above (or legacy `recall` for an older program). The ledger rows it can be asked about are the ones with a `message_ref`: a write through `actions.do` (the ref in its answer), a send it recorded with `sent.record`, and the writes the node's gate forwarded for a gate of its own (the sent-as-user ledger). The capability is not something to agree to: it is shown at install and never asks again on an upgrade.

`InboxThing`: required thread (stable item key), kind, label, title, sender, preview, context, at (when the latest step happened), last (latest-step marker; a change means new activity unless `at` is older than the open item's latest step: that is an earlier step read again, neither counted nor allowed to move the item back), url, `open_url`, `reply_to`, `can_reply`, tier (action / fyi / noise, blank for model), why, done (read / replied: item finished), read, `tags: [{key, value, name}]` (repo / chat / sender user-mutable), rules, extra below, group / id / meta (“Event grouping”).

- Rules: user's original sorting instructions for source / account (extension `triage_rules`). If present, **use only these**, not global hub `inbox.rules`; empty uses global. Hub defaults remain below, user overrides. Multiline allowed, max 4000 characters, truncate excess. Top-level thing field even migrated extra-bearing connectors. Old hub ignores, uses global.
- Fallback connectors put `extra.rule_tier` on every item; model sorts first, fallback admits unclassifiable items even without tier. Ordinary connector extra reads only this field. Extension connectors without fallback need a working sorting model to enable.
- Tier is fallback for unavailable / quota-exhausted / failed / timed-out model. External-extension connectors without tier have no fallback: new items sort before admission; unclassifiable items **do not enter Inbox this round**, are not stored, and are returned again by next memory-only `inbox.collect` without special work. When model recovers they enter. `GET /api/v1/inbox` triage reports the waiting count.

**Connectors migrated out of hub** (`connector.MigratableConnectors`, currently lark): thing may include extra source, account, `account_name`, `legacy_id`, avatar, count, `started_at`, `rule_tier`, and old lark / doc / moment block. Hub reads these only for migrated connectors, retaining legacy presentation only with one such block; `rule_tier` alone, e.g. GitHub takeover, remains generic. Legacy items have original block, no generic connector block; app opens Lark chat / document row / post. Thread derived from block: `chat:<feed>`, non-main chat:<account>:<feed>, `doc:<notice>`, `moment:<post>`, continuing original items without duplicates. New item ID uses legacy_id. Changed block with unchanged last (read position / reread document row) still updates item. `inbox.reply` forwards replies / status changes with original hub `client_id` (`assistant/inbox_migrate.go`).

The assistant manager process groups and sorts the Inbox. Connectors still talk only to hub; hub forwards `inbox.collect` unchanged and proxies `inbox.reply`, `inbox.settle`, `group.*` for manager.


Prompt: step, `fields: [{name, label, secret?, placeholder?}]`, hint, error (user-correctable, repeat same step), done, account. Two no-field steps: `kind: "device_code"` (url, `user_code`, interval: show code for website), `kind: "qr"` (url, interval: URL is QR contents scanned by another app, e.g. WeChat). Both kinds poll same step without values every interval seconds until new step / done. Expired QR returns new URL in same step. Program supplies URL only; hub generates QR bitmap, replacing any supplied bitmap.

### Event grouping (group)

Group-capable connectors submit each thread's new messages as a **batch awaiting association**, not one item per thread. Hub model assigns to events. Only when hub initialize `hub.capabilities` includes `inbox_group`; otherwise retain one-per-thread behavior. Only when it also includes `inbox_group_state` may the connector add per-event read / replied state things; the same capability covers the done-event fallback assignments above.

- **Batch**: `inbox.collect` thing has `group: {batch, new}`. Stable batch ID on resubmission, new message IDs transparent to hub. Also thread, context with new text and IDs for model, rules, last; no extra needed. Hub **does not store batch in Inbox**. Once all messages written to events via `group.append`, stop returning batch. If model / fallback / an append failed, resubmit remaining messages next round. Hub associates only one batch per thread at a time; repeated batch / duplicate round submission processed once; other batches wait next round.
  The connector may also place the user's own messages in `context` by position, with sender `我（自己说的，不归类）` and no message id of their own (a trailing `(回复 <id>)` or `(话题 <id>)` names another message); these lines are context only, are not in `new`, and must not be assigned by the model.
- **Two approaches**:
  - **Group only**: hub writes events itself without program call / meta. New ID `<connector id>:<thread>#<first message id>`; thread / kind / label / sender / preview / last / rules / extra from batch. Context includes assigned messages: row containing `id=<id>`, or last batch ID on row, belongs to that message; continuation lines follow it. Heading lines before first ID included in each new event; no IDs means whole context. Existing-event merge appends these rows, updates last / preview from batch. No meta for continues; new event still separate.
  - **Group + meta**: program tracks event metadata; hub calls `group.append` after association, below.
- **Hub owns count / start time**: hub assigns messages, so new count = assigned message count; later batches add newly assigned counts. Ignore `extra.count` because metadata may keep only recent messages and program may not know total. `started_at` read once at creation, immutable thereafter.
- **Event with meta**: `group.append` returns ordinary thing, including migrated extra Lark block / `rule_tier`, plus required Inbox ID (program generates new IDs per rules) and program-owned meta (messages, etc.). Hub stores / returns verbatim to model / program, **never parses**. Context contains event text for triage and drafting; at / last from latest message. Hub writes by ID; model title / summary / tier, `triaged_by: "model"`. Fallback tier from `group.fallback` `rule_tier` (existing event uses returned thing `rule_tier`), program title, reason By Rules, `triaged_by: "rules"`; this version not resubmitted to model. Unchanged last means retransmission, no store / push.
- **Unknown capabilities**: a hub logs an unknown **extension-provided** connector capability once per extension / capability, removes it and keeps the connector running. Built-in connectors remain strict.

### Call context

`tools.call`, `actions.describe` and `actions.do` also say where the call comes from, so a connector can apply limits of its own:

- `track`: the calling conversation's track, its slug (`main` for the main track); absent when the hub cannot tell.
- `track_kind`: the track's kind; absent when not known (the main track).
- `categories`: the conversation's information categories (`health`, `finance`, `relationships`, `emotion`, `legal_id`), `[]` for general. **Absent means not known** (an older hub, a turn not tagged yet): take it for sensitive.

All three are optional and additive (no version change): a program that ignores them works as before. Whether the owner is asked to confirm a write stays the hub's decision, never the connector's. A connector built on `server/internal/connector/serve` reads them with `connector.CallContextOf(ctx)` inside `Call`, `Describe` and `Write`; an SDK program reads them from the params (`ConnectorCallParams`, `ConnectorDoParams`).

### Pictures in a tool's answer

A read tool can hand the model pictures to look at (frames of a video, the pictures of a post): `tools.call` answers `{text, images: [{mime, data, caption?}]}` (`ConnectorToolImage` in the schema; the Go SDK's `ext.ToolImage(data, caption)`).

- **Who takes them**: a hub whose `initialize` lists the capability `tool_images` (`hub.capabilities`). An older hub ignores the field and gives the model the text, so the text must stand on its own; a program can check the capability before it spends work on pictures. A program that sends none answers as before. The protocol version does not change.
- **What the model gets**: the text, then for each picture a line `[image 1 of 2] <caption>` and the picture as an MCP image block (`connector.ToolResult`). The caption is one line, its first 200 characters, without control or format characters.
- **Limits**: each picture a whole JPEG, PNG or WebP (the hub reads the type from the bytes; `mime` is a hint, and a mislabelled picture goes out as what it is), at most 1 MiB and 2000 pixels a side; at most 16 pictures, 4 MiB and 8 million pixels in all. The hub decodes each in full: a broken picture sent to a model can fail every later turn of the conversation.
  - Why these: 1 MiB keeps a picture whole in what the transcript keeps; 2000 pixels a side is the most Claude takes in a request with more than 20 pictures; 4 MiB in all fits a source runtime's 8 MiB message once in base64; 8 million pixels (about 11,000 tokens) keeps an answer inside Claude Code's MCP output limit.
  - A picture over a limit is left out, and a line after the text says how many and why (`[2 images left out: over 1 MiB]`).
- **Where they go**: to the assistant and, for `agent_tools`, to coding Agents, through `personad mcp` or the node's `mcp.call` like computer use's screenshots. Claude Code and Codex give MCP pictures to the model (Codex only without `structuredContent`, which Persona's MCP server never sends, and only for a model that takes pictures); DSH does not and says so. A runtime that drops them still has the text, the lines and the note.
- **Where they don't**: `catalog.call` (subscriptions), `actions.do` and `personad tool` carry the text only.
- **In the web app**: the pictures are image items on the tool call's card, loaded when shown (`lazy_images`), from the Claude transcript and from Codex's (`McpToolCall` image content).
- **Privacy**: they stay in the conversation's transcript on the computer that runs it, like computer use's screenshots, and never in the hub's log, the extension's audit or its stats. An extension whose pictures are other people's content says so in its own description.

## Program calls hub

| | Parameters → result | Notes |
| --- | --- | --- |
| `secrets.load` | `{}` → `{data}` | Connector-owned secrets (session / token), encrypted in hub DB; absent data empty |
| `secrets.save` | `{data}` → `{}` | |
| `secrets.delete` | `{}` → `{}` | |
| `credentials.gh_token` | `{machine, host?}` → `{token}` | Computer gh token, only extensions allowed `gh_login`, otherwise permission_denied. Missing token errors `no_machine` / offline / `node_too_old` / `no_gh` / not_signed_in. Token memory only, never disk / logs / returned to anyone |
| `sent.record` (the hub's own name, not `connector.`) | `{target, text, summary?, session_id?, machine_id?, message_ref?, setting?}` → `{}` | Keeps a send the connector made in the user's name outside the write gate in the sent-as-user ledger. Only for a connector whose manifest has `sends_as_user`, else permission_denied; `text` and `target` (an object) are required; at most 60 calls at once per extension and then one a second, else rate_limited with `retry_after`; the hub sets the row's origin and `let_through` itself |
| changed event | `{scope}` | Inbox changed (the only scope). Inbox: collected right away. |

If the extension also contributes events, hub event.<name> is delivered to `serve.Listener` connector Hear(ctx,name,params) in own goroutine, no response. Without implementation, it is dropped.

### Source catalog

The optional `catalog` capability lists subscribable read-only sources, with stable ids, short tool names, object input schemas, optional read-only annotations, positive interval/rate limits and pull recipes. It is additive: protocol stays at version 2, and older hubs drop this unknown capability at extension registration while retaining the connector's ordinary tools.

In process, implement `connector.Catalog`; callers use `connector.ReadCatalog` and `connector.CallCatalog` to validate and enforce read-only admission. Without the capability, these helpers derive one source from declared `tools.list` and call it with `tools.call`. A name also listed as a write is refused; no catalog call uses `actions.do`.

The generated SDK requests/results work with `ext.Methods`. `wire.CheckConnectorCatalogJSON` validates original results, and `exttest.CheckConnectors` and server `CheckProgram` share its semantic checks. `CheckProgram` calls only `catalog.list`, not the tools in it. Recipe execution, data mapping and schedules belong to the later subscription runner.

## Command line

Connectors may give the assistant a CLI: declare cli, provide `<id>_cli` tool in unlisted so model tool list omits it.

- Logged-in connectors: before every assistant message, `assistant.prepare` clis tells node to write a PATH wrapper, `exec personad tool --cli <id> "$@"`. The default assistant uses `~/.persona/assistant-bin/<cli>`; other directories have separate command bins. The node keeps wrappers and connector lists per canonical assistant directory, removing that directory's wrappers on logout; sessions using the same directory share its state. CLI can call only **logged-in connector tools** with `<id>_` prefix from its session directory's list, only from Persona-launched assistant processes.
- `personad tool --cli <id> [--format json|text] <words…>`:
  1. Call `<id>_cli {argv, stdin?}`; standalone - reads stdin. Parse only, no external service. One JSON result:
     - `{name, call: {tool, args}, render?}` selects call, render for text output;
     - `{name, exit, stdout?, stderr?}` direct help / usage / invalid-word result, exit code.
  2. Call `call.tool` as assistant named call; writes still hub connector_gate.
  3. `--format text` + render calls `<id>_cli {render, result}`, result previous tool text, → stdout to print.
- Default output one JSON line, original tool text. Failure stderr `{error, kind, retry_after?}`, text format `<name>: …`; usage mistakes too, before anything is called (no tool or connector, an unknown option, `--format` without a value, arguments that are not one JSON object: kind `usage`), while `-h` / `--help` prints the usage on stdout, exit 0. Exit codes: 0 success, 1 failure, 2 usage, 3 unavailable (node / hub unreachable, logged out), 4 rate limit with seconds `retry_after`, 5 user / `connector_gate` denial, 130 interrupted (Ctrl-C / SIGTERM before result; pending approval card withdrawn; approved executing write may have happened, verify before retry; not node / hub failure).
  Codes follow hub / node categories in `mcp.call` `error_kind` / `retry_after` ([protocol.md](protocol.md)), not wording. Gate denial, logged-out connector, `rate_limited` state / program error carry categories.
  Only old hub / node without category uses wording: The user declined / (`connector_gate`) do not allow → 5; is not available / Persona hub error → 3; `限流中，N 秒` / `限流，N 秒` / `还要 N 秒` (“rate limited, N seconds” / “N seconds remaining”) → 4, `retry_after` N. Rate-limited status without seconds also parses state.error this way.
- `personad tool <tool> [<JSON args> | -]` calls directly, same restrictions / output. The one exception is an Agent's own tools (such as a worker's `report_to_supervisor` or a Supervisor Agent's `task_review`): from an Agent's pane or Codex thread they go as that Agent's call, decided by the hub for it, never as the assistant's and never reaching a connector.
- How long a call waits: up to 30 minutes, for a write waiting for the owner's confirmation. A tool that only reads (`ReadToolWaits` in `server/internal/assistantwire/read_tools.go`: the A2A, resource and to-do reads) gets 30 seconds, then fails as unavailable (exit 3) with an error naming the tool and what did not answer; a read changed nothing and can be made again. On macOS, a call started in a folder that does not answer moves to `/` after 2 seconds instead of waiting for the folder, as a Go program otherwise does before `main` (`server/internal/startdir`); `secret_store` and every other command still wait for their folder.

## Errors

`error.code`: `not_initialized` (method before init), `no_capability` (undeclared capability), `unknown_method`, wrong_protocol.
Legacy `recall` answers with `not_recallable` and `recall_unknown` besides (above); current `recall.do` returns those outcomes in its `status` instead. `catalog.call` refuses a tool outside its read-only catalog with `not_read_only`. `tools.call` / `catalog.call` / `actions.do` upstream rate limits return `code: rate_limited` and optional `data: {retry_after}` seconds, fractional allowed, hub rounds up. CLI exits 4 / reports `retry_after` without required message wording (optional code, no version change).
Other errors have only human-readable message, **no secrets or body text**.

## Requirements

- **Writes only in response to `actions.do`**: program may declare actions, but hub invokes `actions.do` only after `connector_gate` (owner confirmation by default). Program cannot initiate writes. The same holds for `recall` / `recall.do`, which deletes: the hub calls it only after the user agreed to that recall. Hub truncates `actions.describe` summary with `connector.cardMost`; card shows recipient / full content.
- Secrets only via `secrets.*`, never local files / logs.
- Logs / errors contain no bodies, numbers, tokens.
- Status / `inbox.collect` memory-only, no network. Program owns polling loop, emits changed for new data.

## Versioning

Current 2. Changed field meaning / removal increments; optional additions do not. Hub accepts identical protocol only.

## Conformance tests

`conformance.Check(t, c)` places Go connector on program side via `serve.Serve` / pipe pair, calls every declared capability directly and over wire, requiring byte-identical JSON. Lost fields / changed types fail. Test both legacy init / bare methods and initialize / connector.*. Process initialization also checks manifest contributions / unknown connector no_contribution. `extension/conformance` checks the overall process protocol. The GitHub and Messages connectors' tests run this. `TestWireTypesAreTagged` requires explicit snake_case wire names. A program outside this repository cannot import `server/internal`: it uses the SDK's `exttest.CheckConnectors` / `exttest.Start` (above).

### Other languages: `CheckProgram`

Without Go implementation to compare, `conformance.CheckProgram(t, manifest, run, init, opts...)` (`server/internal/connector/conformance/program.go`, method checks `program_wire.go`) exercises running program from hub side. For each manifest connector, call declared capabilities in hub order, **strictly decode** each response to hub Go type: `DisallowUnknownFields` catches extra fields, nonsnake_case keys, non-RFC 3339 dates; separate key check because Go matching is case-insensitive. Every response, the program's own calls and its events are also held to `connector.schema.json` (`wire.ValidateResult` / `ValidateParams`), and so are the params the hub sends. Then enforce hub invariants:

| Method | Decode type | Additional requirements |
| --- | --- | --- |
| initialize | `plugin.InitializeResult` | ID / version match; connector contributions field-identical to manifest except capability order |
| status | `connector.Status` | Known state; ok has no error; other states except `not_configured` require error / guide. `guide_url`, when present, is an HTTPS fix page and carries no secret |
| `tools.list`, `actions.list` | `serve.ToolsResult` | Unique <id>_-prefixed names, descriptions, `type: object` `input_schema`; tools / actions names distinct |
| `tools.call` | `serve.CallResult` | Each read tool with empty args returns result or explanatory rejection |
| `actions.describe` | `serve.DescribeResult` | Each write with empty args rejects or returns summary / `action.visible` |
| `inbox.collect` | `serve.CollectResult` | Twice: nonempty unique stable threads, declared kinds, known tier / done; unfinished has at / last; `can_reply` has `reply_to`; tags key / value |
| `thread.page` | `connector.ThreadPage` | First Inbox thread, oldest first, ≤limit; unique nonempty IDs / at; non-event non-mine has sender name; text or media; `chat.reply` own action with chat / text. If before, earlier page no duplicates / newer messages |
| `thread.media` | `connector.Media` | Once only if page has ref |
| `catalog.list` | `connector.CatalogResult` | `catalog` declared only: unique stable source ids and short tool names, read-only tools, object schemas, positive limits and valid recipe shapes/references. No catalog tool is executed |
| `login.step` | `connector.Prompt` | Fields, done, `device_code`, or qr; QR url / interval / step, `WithLogin` polls until done. Input step nonempty name (empty restarts); done requires account |
| logout | `{}` | Only last after `WithLogin`; status no longer ok, secrets deleted via `secrets.delete` |
| `connector.changed` event | `serve.ChangedEvent` | Own contribution, events declared, known scope |
| program `secrets.*` calls | `{contribution, data?}` | Own contribution present |

Manifest also checked: capabilities implemented by `connector/proc.Conn` plus promise-only fallback; fallback means each nongroup-batch inbox item has known `extra.rule_tier` / tier. No duplicate capabilities; kinds only with inbox; `kind_descriptions` keys declared. **Never call `actions.do`** (writes only after gate), `recall` / `recall.do` (a recall deletes a message) or `inbox.reply` (user Send); a manifest may declare `recall`, which `CheckProgram` accepts without calling even the read-only `recall.can` preflight.
`WithLogin(values)` fills fields each step, requires ok afterward; fixture backends only, never real credentials; leaked supplied secret fails. `RequireData()` rejects empty `inbox.collect` / `thread.page`, preventing empty implementations passing.

For your program: first `extension/conformance` start / stop / handshake, then fresh process `CheckProgram`; internal packages cannot be imported by other repos, so tests live here:

```go
m, _ := extension.Parse(manifestJSON)                                // persona-plugin.json
progconf.Check(t, m, progconf.Program(t, "bin/my-connector"), plugin.InitializeParams{})
conformance.CheckProgram(t, m, progconf.Program(t, "bin/my-connector"), plugin.InitializeParams{},
	conformance.WithLogin(map[string]string{"token": fixtureToken}), conformance.RequireData())
```

**Wire fixtures**: `server/internal/connector/testdata/wire/<program>/*.json` contains the program's JSON response for each method, using **synthetic data** with no real accounts, names, group names, or addresses. Examples use only `https://chat.example.com`, `user_example_a`, and `127.0.0.1`, together with a `persona-plugin.json`. `TestExampleChatWireFixtures` strictly decodes every fixture according to the table above and checks its invariants; a fixture absent from the table also fails. `TestCheckProgramCatchesDrift` feeds fixtures to a pure-Go fake program and checks that field-name, order, and cursor changes make `CheckProgram` fail. Thus Go type changes such as renames or field removals fail even when CI has no Node, reminding the program side to follow. The current set uses the neutral `examplechat` connector (Example Chat): a chat-service connector signing in with a service URL and application key, with direct-chat, group, and mention items, and sends gated by `confirm_always`. Its shapes follow a real chat-connector extension's output, but its names, tools, and wording are examples. The extension's own repository keeps fixtures of its real output and checks them with the live tests below.

**Cross-repository live tests**: `TestConnectorProgramFixtureServerLive` runs any external connector that signs in with a service URL and application key (`base_url`, `app_key`) against a fixture server for that service. `PERSONA_TEST_CONNECTOR_PROGRAM` points to the connector startup script named by the extension manifest's `runtime.command`; `PERSONA_TEST_CONNECTOR_FIXTURE_SERVER` points to the fixture-server script. The test runs the server with Node, `PORT=0`, bound to loopback. Node and both environment variables are required; missing either variable uses `t.Skip`, leaving existing tests and CI unaffected:

```sh
cd server
PERSONA_TEST_CONNECTOR_PROGRAM=<extension directory>/<runtime.command> \
PERSONA_TEST_CONNECTOR_FIXTURE_SERVER=<fixture service script> \
go test ./internal/connector/conformance -run FixtureServerLive -v
```

Without a fixture server, if the program has a fake backend, set only `PERSONA_TEST_CONNECTOR_PROGRAM` and use `TestConnectorProgramLive` here (`internal/` imports are restricted to this repository). The caller sets the fake-backend environment variables, which the program inherits. Login steps receive no values; the fake backend marks the QR step scanned itself:

```sh
cd server
PERSONA_TEST_CONNECTOR_PROGRAM=<repository>/<extension>/bin/<program> go test ./internal/connector/conformance -run ConnectorProgramLive -v
```

Package `persona-plugin.json` is one level above bin. Fixture service prints **one JSON line**: `base_url`, `outbound_sends_enabled`, accounts, each key for read / events and separate send_key. Test uses `base_url` / first account key for login `base_url` / `app_key`, never send_key. Nonloopback `base_url` or `outbound_sends_enabled` not explicitly false rejects login.
Outbound sends remain disabled; synthetic accounts / test keys only, never real accounts. First `extension/conformance.Check` for lifecycle / handshake / errors, then fresh program CheckProgram.
