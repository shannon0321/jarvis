# Node runners: reloading a node without cutting its turns

A resident node (`personad node --service`) is a thin service that keeps the resident host
(`personad node --attach --supervised`) running. The host is the node's controller: it serves the manager's
connection, `runtime.sock`, `node.sock` and the hooks. A new build reaches the host by an in-place exec that keeps its
listening socket (`nodecmd runResident`).

On Linux and macOS, the service checks `node-attach.log` once a minute. Once it exceeds 10 MiB,
the service keeps its newest 10 MiB in `node-attach.log.1` and truncates the active file in place.
Existing append descriptors from the service manager and detached children keep writing to the active log.

A service manager that starts `personad node --attach` itself, from a definition older than the service, gets the
service all the same: the process it started runs as `node --service` and starts the host below it
(`nodecmd.legacyService`). The definition is not rewritten.

## What a host reload waits for

`reload.HostWork` gates the exec. It counts only work the host process itself would cut:

| Held back by | Not held back by |
| --- | --- |
| A busy headless conversation the host runs (`assistant_keep.go`) | A terminal Agent: it runs under its terminal engine |
| A busy built-in companion still served inside the host | A driver in a runner (below) |
| A start not finished, a launcher switch under way | A pending hook question: `nodeclient.Hook` re-asks it on the next host |
| A node RPC or `node.sock` tool call in progress (admission) | A tool call that comes while the host drains: the node answers `retry` |
| A session on its way between two runners | A session that waits for its move: once a build is staged the host starts no move of its own |

A computer keeps hundreds of quiet sessions and moves them one after the other, so a host about to be replaced leaves
the rest of them to the next one; a message still moves its own session first. The log names what holds a reload
(`held_by`).

The resident announces the exec to the manager (`EventRestarting`); the manager keeps the machine and its sessions
listed for up to 30 s while it reconnects (`devices announcedReloadGrace`), so a working terminal Agent is never shown
as gone.

The next host serves a manager only once every runner alive in the registry has listed its sessions, 10 s at most
(`runnergen.Rejoin`). Until then the standby has `node.sock`: it keeps hooks for the manager, and a tool call is asked
again by its client. A host that answers before it has heard its runners tells their Agents as stopped and refuses their
tool calls. A runner that ended with the old host is not waited for.

A question that an Agent has open goes on too. Its runner asks the next host as the first thing on that connection and
does not ask it again there, so the host keeps the question and puts it to each manager that comes, under the same id,
until one answers.

## Tool calls across a host swap

`personad mcp` gives each tool call an attempt id. A call whose answer was lost after it was sent (the host was swapped
or killed) is asked again with the same attempt, marked `resume`, for up to two minutes. The host answers a repeat from
the run under way or its result (`node/mcpledger`). A journal file per attempt (`<home>/mcp-ledger`) is written before
the call goes on: empty while it is out, then holding its answer, so the next host answers a repeat with that answer,
or, with no answer yet, tells the manager the attempt was sent before (`prior`). An answer lost on the way (the
manager's connection dropped, the host went away) is never kept as the answer: the journal stays empty and the next
repeat asks again. The manager answers a repeated attempt from its own record of it (`assistant/mcpdedupe`, which
keeps no answer whose call was cut off), or, when it has none, says the call may have run instead of running it again.

A client learns that the node keeps a ledger from the node's answers (`call_ledger` on a tool list or a tool result),
and its first call of a new process carries an attempt from the start, so the first call to be cut off is re-asked
too. Older clients send no attempt and keep the single try; older nodes never say `call_ledger`, and a client does
not re-ask them.

## Runners

The resident service runs every built-in driver that can move (`codex`, `claude`, `agy`) in a runner of its
own. `PERSONA_NODE_RUNNERS=off` in the service's environment keeps them all in the host (the emergency switch); a
comma-separated list keeps the others there. Windows keeps them in the host whatever it says, and so does a node with
no service (`node --attach` or `--stdio` on its own): nothing would start its runners. A kind left in the host holds
the host's reload back while it works.

- The installed service build starts its own runners with `personad node runner --kind <kind>`. Each runner names
  its generation (its version) and runs in a session of its own, so neither the host's exec nor the service's stop
  reaches it. When the executable changes, the service checks it before starting runners. A verified resident service
  switches first and starts its own runners.
- A runner registers in `<data dir>/run/runners`: `<kind>-<gen>.json` (its instance secret, pid, process identity, the
  fingerprint of the build it runs and, added by the host, since when it drains) and `<kind>-<gen>.lock`, which it holds
  while it runs.
  `<kind>-<gen>.epochs.json` keeps its managed sessions' tool catalog epochs, which the next host restores (never
  lowering one), so a supervised session's tickets hold across host restarts too.
- It dials `runtime.sock` as a runtime and again whenever the host goes away; its driver, its app-servers and their
  turns go on meanwhile. The host adopts it as the built-in companion only when it proves to be the registered runner
  (its instance, and the connection's peer process is the record's). Its session tool tickets are signed with the
  runner's instance, so they stay valid across host restarts. A ticket of a runner that the host does not take for the
  session's owner, as for a moment while a session changes over, lists no tools: the answer is an error, never an empty
  catalog. The session's MCP server asks again, and goes on asking after an empty first list (`watchTools`).

## Generations

**Rule.** The service starts the verified installed build for each kind on its next pass unless that build
already has a live runner. During overlapping upgrades, earlier generations finish their own turns.
The host records when a generation begins draining and reports it as pinned after one hour, even across
host replacements. **Reject** using drain age or the number of predecessors to delay an installed runner.
The [upgrade replay](../../scripts/test/live_deploy_e2e.py) starts new turns before releasing the oldest ones.

A runner that never registers, or ends within a minute of its start, is started again
after 10 seconds and then after twice as long each time, up to 10 minutes: registering is the proof of a build, and
until one does the older generation serves. The host (`node/runnergen`) then:

- makes the installed build's newest runner of each kind current, or the newest there is while none of it runs. Which
  runner is newer is when it registered, so a host that starts again decides the same;
- confirms the current runner is serving before draining any predecessor of that kind. A draining runner
  starts no session and writes no state file. The installed runner starts new conversations. Existing
  conversations follow their committed owner even when older connections reappear in a different order.
- moves a live session only at a quiet boundary. A driver advertising `ownership_epoch` snapshots the
  session without stopping it. The successor validates that snapshot. The host journals it, seals the
  unchanged source against native writes, commits the successor registration and epoch, and verifies
  adoption before releasing the predecessor. Pre-`ownership_epoch` predecessors lack non-destructive
  live snapshot/seal RPCs (`runtime.prepare_release`/`runtime.seal`), while draining Codex/Claude
  predecessors disable idle reaping and Antigravity keeps assistant/unstored servers live: to drain their
  quiet sessions onto an `ownership_epoch` successor without leaving superseded runners pinned, the host
  blocks new host-dispatched mutations while moving and refuses release while a tracked legacy host RPC is
  in flight, queries the successor's capability and baseline freshness (`runtime.offline_records`, aborting
  before release if either fails), calls legacy `runtime.release` (refused with `agent_busy` if a turn,
  command, or card is active), journals a target-fenced `Pending` record, adopts with freshness checks
  (`runtime.adopt_batch` / `runtime.adopt` plus `runtime.ownership` / `runtime.writer` reconciliation), and
  commits durable epoch advancement before updating host routing (retiring only the stale predecessor row
  when the successor preserved a newer record). Pre-epoch binaries still carry two inherent legacy boundaries
  until replaced: `runtime.release` deletes the predecessor's in-memory session before journaling, and a
  host RPC that times out locally cannot be epoch-fenced on the remote pre-epoch runner. The strict
  commit-before-release invariant holds unconditionally for all `ownership_epoch` transfers. If the serving
  target lacks `ownership_epoch`, live moves wait without retry storms; processless sessions can still move
  through the offline batch protocol.
- keeps each session's epoch and unfinished record in `run/runners/session-ownership.json`. The host
  imports `session-epochs.json` on first use. A legacy host can rewrite its own journal during rollback
  without erasing a transfer. An interrupted move resumes at its recorded phase on the same registration. A lost adoption
  reply requires its epoch receipt. A different target needs proof the recorded one exited. An invalid
  record waits for explicit recovery. An unlistable record waits for discovery, a different generation or
  explicit recovery. These waits survive reconnects. Eight consecutive failures of an
  automatic move pause it for the same generation pair and session epoch. A later quiet boundary or explicit input
  can try again.

**Rule.** When a live pre-epoch source refuses `runtime.release` as busy at the retry limit, keep the
pause with that source registration in the session epoch. Resume on observed work followed by quiet,
an offline listing, a new source or explicit input. The source still owns the session.
**Reject** repeating release after replacing only the host or destination, treating a busy target as a
source refusal, or inferring permission to retire from the pause. See the
[mixed generation replay](../../server/internal/node/runnergen/coordinator_test.go).

**Rule.** Stamp native commands at dispatch and check their epoch again in the driver. A command
admitted before a seal must finish first. Keep calls fenced while a transfer remains unresolved.
**Reject** routing on a wait timeout, choosing a writer by reconnect order, releasing before durable
commit, or treating a busy response as proof of an adoption. See the
[transfer fault cases](../../server/internal/node/runner_transfer_test.go).

**Rule.** A runner keeps its drain state across host changes. A verified runner reports it in
`runtime.hello`. When it disagrees with the election, is missing or a drain reply was lost, confirm the
elected role with `runtime.drain` before a fresh session or incoming handover. A rollback can require
sending `false` to the current runner. If a drain overtakes the start, the runner's
`draining` code proves it refused admission. Retry once on a different current runner of the same kind with the
same launch identity and the successor's tool binding. Only the final result reaches task supervision.
**Reject** inferring readiness from connection order, replay after an uncertain reply or counting a drain
refusal against launcher health.
See [the concurrent start test](../../server/internal/node/runner_generations_test.go).

Every row of a draining runner is one the host can move, one at work, or not the runner's to hold (a subagent goes with
its conversation, and a row the host was never told of stays in the CLI's own files). A session whose process went has
nothing at work: the driver ends its background commands, sub-agents and compaction with it (`harness.EndWork`), for
one that kept them would never move, and would hold a node without runners back from every update. How long a session was unused
decides whether a restart lists it again, never whether it moves. An input nobody knows the CLI took holds its session
for two minutes; its message ID then moves in the record, and a repeat is still answered as uncertain. So a drained
runner ends once nothing of it works. A draining runner that keeps no session steps aside. The current runner resumes a moved session on its next message:
Claude Code by its session, Codex by its thread, Antigravity on its conversation; a stored Claude session's items are
read from its transcript until then.

- A kind absent from the installed build still rejoins under its original runner lease and drains without a
  successor. Once its inventory shows zero live sessions, it can retire. Selecting a built-in kind to run in the host
  stops its separate runner at startup.
- The `claude` and `agy` runners ask the host what only it knows (launchers, transcripts, session tool tickets,
  Antigravity's windows and database) over the same connection (`runner.*`), and while no host listens they use the
  last answer they had.

## What a machine shows

Each session row the node lists says which of its processes drives the session: `controller_driven` (a headless
conversation, a companion in the host, a start or switch it makes), `runner_driven` (a runner), and `runner_stale` (a
runner of another build than the controller's). A terminal Agent says neither. `machines_list` counts the sessions at
work by it:

- `blocking_sessions`: what an outdated controller drives itself, which it finishes before it activates the new build.
- `draining_sessions`: what runners of an old build still finish: a stale runner's, or, while the controller is
  outdated, its build's runners'. A busy runner of the current build is in neither count.

`runner_stale` compares a runner with the build installed on the node. Against the hub's build, a node that announces
`runner_builds_v1` reports its installed build and each live runner's generation (`node.info` `runners`, again in a
`node.runners` event when they change): `machines_list` shows `runner_builds` (`behind`: the kinds whose new sessions
start on another build than the hub's; `pinned`: the generations drained past the bound), and a task that starts on
such a runner gets the hub's build staged there or a warning on its card. An older node reports nothing, and nothing is
claimed about it.

## The assistant's settings

A setting an assistant chat's process cannot take while it runs (its launcher or model, a larger context window, its
tools, a start-only permission mode) waits for the turn's end: the chat's row says `pending_restart`, and the first
message after the turn resumes the chat in a new process. The reply under way is never cut for it.

## Headless conversations

The controller still owns the headless assistant processes. A busy turn delays its reload. An idle
conversation resumes in a new process on the next message. Recovery after a crash starts from durable
input evidence. Changing a process setting during a turn leaves `pending_restart` on its row.

Any change of process ownership must preserve permission checks, authenticated tool and hook routing,
pending controls, model fallback, compaction, replay and recovery without repeating side effects.
Keeping pipe descriptors across an exec cannot protect an in-flight turn from a controller crash.
A runtime session can reuse generation fencing. A pipe-owning runner would need an ordered replay
protocol. The choice of transport and any change to the command proxy available to scripts remain open.

Check both engines under repeated generation swaps, an abrupt controller exit, guest and bypass modes,
phone approval, automatic and manual compaction, and a setting change during a turn. Verify that
the stream is continuous and that the new generation takes over without interrupting active work.

## Checks

- `scripts/test/live_deploy_e2e.py [--one-process] <personad fixture-v1> ... <fixture-v4>` deploys a node live in an
  isolated home (with the flag, from a service definition older than `node --service`), with 200 idle sessions and
  runners on by default, while codex and claude turns stream: three generation swaps (the first with a long
  tool call out, the last while the first-but-one still drains) and a host SIGKILL. It checks the controller serves
  each build within 10 s, the installed runner takes new sessions while two predecessors drain, each session's epoch counts its moves, no frame is
  lost, no tool call's attempt runs twice, nothing is left draining, and no old runner or CLI is left over.
- `scripts/test/hub_overlap_e2e.py` switches a real hub between two builds that change no schema while a long download
  runs, then again with `PERSONA_HUB_OVERLAP=0` for contrast.
- On Linux the node updater reads process start times with `ps`; where `ps` is missing, `node.update.begin` refuses, and
  `scripts/test/node_restart_e2e.py` cannot run there. macOS answers from the kernel.
