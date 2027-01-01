# Lifecycle management and upgrades

## State ownership and transitions

The Hub owns the active route generation. The Manager owns durable intent, supervision, and review state. The Node owns admission leases and the session incarnation. An adapter owns its native process, thread, turn, and cursor. Each state has one writer. Inventory, route reachability, and tool readiness are separate observations.

A deployment progresses through Serving, Staged, Quiescing, Switching, Verifying, and Serving on the successor. Staging verifies the candidate digest and compatibility. Quiescing fences only work in the deployment scope and marks each lease as complete, transferable, or still blocking. The switch commits through a compare-and-swap on the predecessor generation and the verified candidate. A pre-commit abort reopens the predecessor. A post-commit rollback fences the successor before reopening a verified image. Every readiness acknowledgement names the process identity, generation, and digest it proves.

## Lock order and drain protocol

The local lock order is coordinator metadata, admission, runtime registry, then session state. Use a short snapshot or reservation before releasing the locks. Database, transport, and executable locks are independent of that order. Release lifecycle locks before performing I/O, calling a peer or adapter callback, waiting for a child, or publishing a completion. A durable epoch check at the write boundary protects authorization after the snapshot is released.

Fence preparation follows ownership from Hub toward Agent within the affected scope. Completion, checkpoint, and handover receipts flow back up as messages. Retain those paths throughout the drain. Keep health, interaction answers, MCP completions, and owner admission available. An operation that requests activation returns after staging. Its own request or tool lease cannot be required to complete while it waits for activation.

**Rule.** Open the slot transport for the Manager handshake before foreground admission. Bind admission
to the slot and the Manager connection that answered. Drain foreground requests before closing the bus,
then join ordered node events and their archive writes before closing the Manager database.
**Reject** dispatch based on a prior connection, replay of a write after a lost reply, or closing the
store while a queued observation can still write ([swap tests](../server/internal/hub/swap_continuity_test.go)).

**Rule.** Fence WebSocket registration before taking the restart snapshot. Give all clients one
shared deadline for their socket writers to finish the restart notice before the closing handshake.
**Reject** treating an empty queue as a completed write or waiting a separate timeout per client
([restart tests](../server/internal/hub/restart_test.go)).

**Rule.** Compare a source-managed peer's build with its role in the publisher's receipt. During a Hub switch,
bind each child Manager to its Hub's generation. Use the executor's admission list for a service Manager or
a handover within the same Hub build. Legacy bundles share one version stamp. The Manager owns Node update
status and compares a Node with the package for its program and platform.
**Reject** comparing independent role keys, including using a Hub role key as a shared stamp when its receipt is missing
([Manager build warning replay](../server/internal/hub/swap_continuity_test.go)).

## Owner input

Authenticate owner input before assigning it priority. Persist the intent and its client message ID before scheduling it. Preserve order among owner inputs for one logical session and reserve capacity across the scheduler, transport, and Node admission. Yield new automatic work while owner input waits. Invoke only the adapter's negotiated steer or checkpoint operation and address the verified native turn. Within three seconds of admission, return the observed application, deferral, or uncertain disposition and its reason. Measure first output separately. A native acceptance reply and a transcript application receipt are separate events. Authorize a turn to act for the owner only after the native receipt proves that the turn received the authenticated input.

**Rule.** A managed adapter persists each native terminal boundary with its session and repeats it in inventories until the Manager commits its cursor, native identity and active logical epoch together with completion. Deduplicate by native identity within that epoch because restoring old history can restart a cursor. The relay suppresses the outstanding delivery if its acknowledgement was lost. Keep admission, input application and detached work independent. See the [replay tests](../server/internal/assistant/terminal_replay_test.go).
**Reject** acknowledging a prompt on timeout, completing a tracked turn from a stopped row or an empty transcript, or replaying a retired segment into its successor.

## Resident Node activation

Observe locally installed images independently of the conversation that requested the update. Bound each drain to 120 seconds and the final handover acknowledgement to one second. Record a blocked candidate as Deferred and reopen admission until the next idle boundary. Coalesce requests for the same image. Treat a superseding digest as a new candidate. An expiring preparation leaves the verified running process serving and keeps a valid candidate eligible at the next idle boundary. Preserve active work, including its input and receipts, through any allowed transfer. Use the existing listener and process identity fences for handover. Verify the successor executable and its Manager handshake, inventory, and tool readiness. A watchdog acts only on the process generation and candidate owned by its transaction.

On Linux and macOS the installed Node service supervises a detached resident runtime host. The host owns the `node-attach.sock` lease, CLI stdin/stdout, the session registry, local MCP socket, and event cursors. The service may exit and be replaced while the host keeps the Manager connection open. A successor service observes the listener lease before starting a host. Linux units use `KillMode=process`. macOS jobs use `AbandonProcessGroup=true`. The host starts in its own process session.

### Restart boundaries

| Entry point | Work that must survive |
| --- | --- |
| Hub blue-green switch | The edge changes Hub generations. Before closing the bus, the departing Hub asks capable Managers to finish passive waits and flush replies within the shutdown budget. Resume waiting on the next handshake. Reject replaying a forwarded request or requiring the Manager to restart. The independent Manager owns its Node transport and outbox through the switch. |
| Manager executable watcher | Fence automatic launches, including prerequisite and supervisor sweeps, and retry-capable tools for the verified candidate. Join admitted effects. Keep completion paths available during the drain. Track replies, including refusals, through their writes. Check all temporary Nodes. Reject stale observations and replay of uncertain dispatches. The watcher and control requests each own a preparation. Only the last withdrawal restores queue and room waits. A committed reservation stays closed through shutdown. See the [handover replay](../server/internal/assistant/idle_pressure_test.go). |
| Linux systemd and macOS launchd | The service may be re-executed or stopped and started while its detached host serves. A definition that starts the node as one process runs it as the service from the first build that knows to, and the one activation that gets it there waits for the node to be idle. A service definition change that retires its current host must acquire the retirement lease after the host drains. |
| SSH, machine redeploy, Node RPC, and the executable watcher | Verify the artifact and replace it atomically. Stage while work is active when the resident advertises support, and send the build at once: the computer is not asked to be idle first. Defer host activation only while something the host runs itself would be cut (a headless conversation, a driver kept in it, a start, a tool call, a session's move), never for a runner's turns. Report the installed candidate separately from the version served by the host. |

**Rule.** When the predecessor cannot fence its own admissions, keep the compatible Hub serving through either outcome. Bind each resident's tool and launch admission to its actual connection. Join control replies and retain owner requests in session order at their existing transport boundary. Read original client operation and send outcomes. Count anonymous work through its response without creating an operation ID. Reconcile scheduler runs, prerequisite claims, supervisor links and prepared session identities against the durable writer's records after the serving Manager rejoins.

**Reject** a quiet sample as a fence, an unobserved attachment, a changed identity without a fresh join, a release before authenticated readback, and settlement with an unaccounted or ambiguous effect. A transport receipt does not prove native application. A blocked withdrawal preserves original receipts.

Under the Linux or macOS node service the built-in drivers (Codex app-servers, Claude stream-json and its launcher wrappers, Antigravity's `agy acp` servers) run in runners of their own (`AGENTS/operations/node-runners.md`): their pipes stay with the runner while the host is replaced, and a new build's runner takes each session over only at a quiet boundary through a durable, epoch-fenced transfer, so no turn is cut. Draining generations never delay the installed runner. The host reports those past the drain bound as pinned. Headless conversations, drivers kept in the host (Windows, `PERSONA_NODE_RUNNERS`, a node without its service) and other in-process adapters keep their pipes with the resident host and drain before the host executable changes. Herdr and terminal sessions retain their independent host. A temporary stdio Node ties in-process adapters to its transport, so an SSH fallback may stage a binary but must leave that transport intact. An older resident without a compatible watcher requires a later safe activation.

An accepted update can remain at `pending_reload` across Manager replacement. A staged watchdog can restore its own verified file while leaving the predecessor alive. It gains authority to retire the recorded generation only after the drain and restart barrier are acknowledged. A freshly connected target confirms activation. Machine counts describe the last complete live inventory and remain unavailable when it has not been observed. A host crash, machine reboot, logout that closes the OS login session, or explicit termination of an Agent falls outside live-process continuity.

## Recovery, tools, and supervision

**Rule.** Treat an executor's missing internal catalog key as a temporary failure. Continue only in the same
conversation on the same native variant, under the input reservation, with a bounded attempt.
**Reject** replaying the owner's message because its export is missing, changing effort during recovery or
blocking the composer on a transient diagnostic. See the [catalog replay](../server/internal/node/harness/agy/agyruntime/cold_models_test.go).

Persist the stable public session ID, native identity, launcher configuration revision, incarnation, stop provenance, and last confirmed cursor. Admission serializes recovery and mutation by the public session ID. A restart may restore the same session. An uncertain input remains uncertain until a native receipt or a durable record resolves it. Absence in a partial inventory has no terminal meaning. A resident host that starts therefore serves no manager until its live runners have listed what they run, within a fixed bound. Preserve unadopted records across host reconnects. A runner that cannot list a record waits for a fresh inventory claim, a generation change or explicit recovery. A mismatched record requires explicit recovery.

Keep the local MCP endpoint stable across controller replacement. Authenticate the current session and runtime owner on every call. Scope the tool catalog and capability to the current Manager authority epoch. Refresh the binding for each surviving session before declaring its tools ready. A temporary transport failure produces a temporary status. Retry read operations and proven unadmitted writes within a bounded budget. Reconcile an ambiguous mutation by operation ID.

Persist the supervision event identity separately from its presentation envelope. Allocate one delivery ID for the event and target binding. A retry preserves this ID. A review commits its effect, processed-event records, and next check atomically. A repeated observation of the same native occurrence preserves its time and event identity. Only authoritative terminal evidence can release or reassign a supervisor. A supervisor keeps its role when the last worker leaves. Worker stops and faults cannot target their sender. Suppress a repeated quiet turn only after confirmed delivery to the same binding with unchanged input and review facts.

### Decision authority

The verified session kind and current task assignment determine one parent (`assistant/sessioncap`).
Workers, reviewers and collaborators answer to their assigned Supervisor, or to Main on a directly supervised task.
Supervisors answer to Main. Only Main asks the owner about supervised work. The decision resumes Main and each
parent answers its own child. Reject a different caller at claim, even on timeout, replay or a quoted owner message.
Standalone interactive sessions keep direct owner cards. Secret entry and authenticated system confirmations
remain owner operations.

### Main handover

**Rule.** While Main prepares a brief, hold automatic work at its source and merge ready questions and reviews.
Use `rollover.Domain.HandingOver` until cutover, failure, deferral or three minutes without a turn end.
Automatic runs, watches and Inbox batches keep their existing source queues.
Once the switch owns admission, the Manager's ordered logical input record owns delivery. Activation wakes that
dispatcher immediately. Serve queued owner input first, then a ready relay or the wake for work Main owes.
A relay retains its effects until the recorded input is applied. Queue transfer and native acceptance do not
confirm a supervision run or retire the occurrence.
Only a source envelope bound at logical admission may settle by ID. Revalidate the payload after a
reservation without that proof. Keep a refused review visible and stop delivery to that binding once
the queue checkpoint succeeds.
Reject treating a reservation as proof of admission, merging a stopped review into a later digest or
retrying a changed envelope under its original ID.

A reserved head can resume before dispatch. Persist the Node grant before the physical call. Dispatch and
cancellation contend for that same grant. A fenced, undispatched attempt or a proven busy refusal keeps its
position and payload. A lost reply requires receipt reconciliation on the active segment. A peer without
grants can still confirm delivery, but a missing receipt proves nothing.
**Reject** independent delivery decisions, replay on timeout or missing evidence, and releasing the next
input before the head settles. See the [installation replay](../server/internal/hub/main_handover_installation_test.go)
and [interruption tests](../server/internal/assistant/logical_delivery_test.go).

### To-do lifecycle

A to-do is open or closed. Accepted and cancelled are ways to be closed, never positions of an open one. Every close is
one transaction (`db.Close`): the row, the verdict, the ledger without a position, check or hold, the dependents of a
superseded to-do and the decisions nobody could act on any more. A reply says closed only when that transaction closed
it. Reopening always starts at work. An acceptance is needed only when there is work to accept; a ledger alone is none.

Finishing a turn, passing checks and finishing the last child never close a to-do. The Manager records the result
and requests a decision from the assigned supervisor or Main. A supervisor can dispatch another phase or submit the
parent for Main to review. Only an explicit decision closes work.
**Rule.** A running worker must report completion for its current turn before its supervisor accepts.
**Reject** substituting reviewer proof or a progress update for that [report](../server/internal/assistant/supervise_review_test.go).
The stall watch shares the parent review verdict and resumes once the bounded reminders end without a response.

Main's decision on a child returns outstanding work through the open parent's outbox. An active turn can
queue the message. Reject dropping it on a busy observation or waking again when only the parent decision
remains. Rework resumes its worker and calls for a handoff only for another pending review or question.

Read a hold (a question, card, watch, lease wait or pause) from the one place that owns it. It counts only while the
to-do is open, its Agent is still assigned, and it began after that assignment and the last reopen. Never copy one into
the ledger (`assistant/todo/holds.go`).

A message to a supervisor Agent has one path, the outbox. Its ID is saved with the signals it carries before the first
send, and every try is rendered from current facts under that ID. A try that is refused or not confirmed goes back to the
outbox with a back-off for that Agent, and nobody else is told; the stall watch tells Main once when five minutes pass.
Only an Agent that has stopped for good hands its signals to the conversation above at once.

**Rule.** Honor the nearest supervision choice. With none, Main's `task_plan` assigns a shared Supervisor Agent
at three compatible open pieces in a goal or group. Persist an explicit opt-out as Main. Validate the launch
before saving. On invalid arguments or the third failed start, return the choice to Main and signal it once.
**Reject** choosing supervision in a background sweep, retrying a stopped start after an upgrade or writing
startup errors into the owner's chat. See the [seat tests](../server/internal/assistant/supervisor_seat_test.go)
and [startup replay](../server/internal/assistant/supervisor_auto_test.go).

Missing inventory raises a warning and preserves the
assignment and its questions. Closing a leader leaves its separate workers open for the conversation above.
A deadline reminds the owner and never selects an answer. Idle cleanup preserves open assignments, active
turns and background work. Git checkout and branch deletion require an explicit request.

**Rule.** A coded `draining` refusal of `session.start` proves that no Agent started. Return the task to the
bounded admission queue, including a claimed prerequisite launch. Recheck prerequisites before dispatch.
**Reject** a failure card for a temporary refusal, a second launch after uncertain delivery or an unbounded
retry. See the [queued start replay](../server/internal/assistant/request_prerequisites_test.go).

A prerequisite that is cancelled or deleted never completes. Tell the dependent's owner once and let them decide.

### Scheduled runs

The Assistant's schedule owns a scheduled run from admission to outcome on one history record. Consume the occurrence
and admit the run in one write before sending. Keep what the run still owes on its record: delivery, outcome, retry and
the state for the next run. Only the scheduler's loop starts scheduled work, retries included. After a restart, settle a
run whose delivery is unknown without sending it again and watch a delivered run until its own prompt has been answered.
Bind saved state to the run ID and the conversation the run went into. The latest run sent owns it, an owner's edit
wins, and a run that failed saves nothing.

### Closing worker interactions

When a task is cancelled or superseded, end requests owned by the closed worker assignment and stop its workers. Any other
close ends those requests too, as not given, and lets the workers finish.
Recheck ownership before cleanup and keep later requests and reassigned workers intact. Send authorized interrupts
on the control path while text delivery is held. The Node may withdraw the cancellable requests of the interrupted
turn after it accepts the interrupt. Forced archive may close a verified blocked session and deny or cancel its
captured requests. Preserve owner-only permission, approval, plan and terminal decisions. Authorized supervisors
may answer an ordinary question with text when it supplies no options.

## Compatibility and verification

Negotiate additive wire changes through capabilities. Retain legacy readers for recoverable persisted state. A component must prove the safety properties its upgrade path requires. When a legacy peer cannot provide a native acceptance or application receipt, retain the uncertain disposition and reconcile it without an automatic repeat. Verify mixed-generation recovery, reply loss, owner admission under backlog, and safe activation with deterministic fixtures.
