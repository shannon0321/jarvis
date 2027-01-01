# Agent harness and collaboration

## Authority follows context

- **Rule.** Use the Owner → Main → Supervisor → Worker hierarchy to reduce demands on the Owner's attention.
  The Owner decides intent and grants authorization. Main has the broadest Agent context, the lightest structural
  restrictions, and owns root-goal planning and closure. A Supervisor sees one goal tree and its applicable Owner
  decisions. It plans and verifies that tree end to end, replaces work within it through `supersedes`, and closes
  eligible descendants (`Part && !Owner`).
  Main or the Owner closes the Supervisor's own root goal (`Part == false`). A Worker has the narrowest authority
  and works within its assignment with the inherited context it needs. Workers and Supervisors escalate one level via
  [`report_to_supervisor`](../../server/internal/assistant/tooldocs/tool_docs/report_to_supervisor/SKILL.md).
  [Parent closeout tests](../../server/internal/assistant/todo_parent_closeout_test.go)
- **Reject.** A rigid planner filter on Main or Supervisors, unrelated cross-project context sent to a Worker, an
  in-tree subtask bounced to Main for routine closure, a Supervisor closing its own root, or a Worker changing
  standing rules or bypassing its assigned supervisor.

## Single-Pass Test Ownership

- **Rule.** Assign each check once. Pass the candidate revision, test filters, exit codes and failure evidence
  along with the change. Coding workers run the narrowest tests for changed files or functions. Rerun a test
  only when the code it covers changed. Use Chromium only for visual UI changes. Independent reviewers
  inspect the diff and existing evidence read-only, with zero test runs.
  One authorized Merge-Test-Deploy agent goes directly to one [release gate](../../scripts/test/release-gate.sh)
  on the integrated commit, then [pushes and deploys](../../scripts/deploy/deploy.sh) on success. Only a
  hand-edited merge conflict permits a quick build first.
- **Reject.** Workers running full suites, `release-gate.sh` or repeated `check-fast.sh` loops, reviewers
  running tests, or Merge-Test-Deploy repeating `check-fast.sh`, focused Vitest, Chromium or Go `-race`
  checks before the gate. A handoff never justifies a second run.

## Independent Agent starts

- **Rule.** Dispatch ready work directly. Preserve prerequisites, exclusive resource leases, named Agent
  ownership, verified gateway quota waits and bounded retries after a confirmed runner drain.
  Concurrent retries of the [same peer request](../../server/internal/assistant/agents/launch_window_test.go)
  share one receipt across retry windows.
- **Reject.** Parking or rerouting [independent starts](../../server/internal/assistant/admission_gate_test.go)
  based on machine metrics, active sessions, supervisor or project counts, launcher groups or peer counts.

## The harness owns liveness

- **Rule.** The Manager owns `next_actor` as the single answer to whose move comes next. The board, routing,
  UI and stall detection consume that answer. Every open task needs active work, a scheduled check, a pending
  wake, or a visible Owner item. An idle Agent with the next move needs a scheduled check or wake. Queue wakes
  behind active turns. A worker's open question is its supervisor's move even while the worker runs on. Treat a
  review owed as pending work and an intentional Supervisor `interrupt: true` as
  an expected stop. Cover the transitions in the
  [stall tests](../../server/internal/assistant/zero_stall_test.go) and
  [wake recovery tests](../../server/internal/assistant/supervision_wake_recovery_test.go).
- **Reject.** Recomputing the next actor downstream, leaving an idle Agent with the next move and no trigger,
  losing a wake on a busy turn, counting a review owed as active work, or classifying an intentional Supervisor
  interrupt as `worker_fault`.

## Context flows down and escalation goes one hop

- **Rule.** Inherit the root goal's active Owner decisions automatically and without duplicates in subtask
  `todo_get` and Worker startup and resume context. Deliver them to Workers with standing rules, the L1 knowledge
  catalog and `done_when`. Route managed notifications and escalations one hop at a time along the assigned
  supervision chain. A Worker reports to its Supervisor, or directly to Main when Main is its assigned supervisor.
  Supervisors report to Main, which requests the Owner's decisions. When Main or the Owner externally
  closes or reopens a supervised task, immediately request a wake for its assigned supervisor. Use the
  [decision delivery tests](../../server/internal/assistant/todo_decisions_test.go) to check delivery across a
  continuation.
- **Reject.** Manual copying of root decisions into Worker prompts, a subtask view or Worker resume missing an
  applicable decision, an escalation that skips the adjacent role, or an external close or reopen with no
  Supervisor wake.

## Shared room updates

- **Rule.** Keep room notices to Main one-way and untrusted through delivery. A private wait stores
  Main's observed room cursor and any addressed request on the review. Check each room once per pass
  and batch matching tasks in Main's digest. Only new peer messages bring a check forward. See the
  [room and Main replay](../../server/internal/assistant/room_main_test.go).
- **Reject.** Forwarding owner authority, inviting a reply, exposing private work in a room or waking
  on local messages, task cards, replayed history or replies explicitly addressed to another request.

- **Rule.** A room keeps the outcome of a task supervised elsewhere on the to-do. Only its own
  result queue requests a public reply. See the [room delivery tests](../../server/internal/assistant/rooms_agent_test.go).
- **Reject.** Sending a record-only closeout as a room turn, including on queue replay, or attributing
  its historical model input to the owner.

## Full access

- **Rule.** In `bypassPermissions`, execute permitted tools without asking the owner or supervisor.
  This covers native commands, MCP, messages and task dispatch, including turns triggered by a colleague.
  Use the room's own mode for its conversation and the worker's applied mode for its calls. A full-access
  planner can reuse an available Agent by session or to-do ID regardless of earlier room input. An authenticated
  owner input or answer to `decision_request` starts a fresh causal root. Keep genuine questions, protected
  input, explicit denials and deterministic room secret checks. See the
  [Manager replay](../../server/internal/assistant/bypass_prompts_test.go) and
  [native requests](../../server/internal/node/harness/codex/companion_questions_test.go).
- **Reject.** Turning a hook or external origin into an execution prompt in full access, answering a genuine
  question automatically, treating a quoted answer as owner input, or granting full access in a lower mode.

- **Rule.** The Manager uses Main's applied permission mode and the turn's joined trust for settings.
  Untainted Main in `bypassPermissions` can change its own configuration directly. Untrusted input still
  requires the owner for every write. Keep protected input on the owner's device. Check the
  [settings replay](../../server/internal/assistant/causality_settings_test.go).
- **Reject.** Treating a widening effect as an approval decision, inferring authority from the proposed
  permission mode, or letting an execution shortcut answer a settings fence.
