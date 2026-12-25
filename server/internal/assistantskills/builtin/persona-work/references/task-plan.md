# Planning tasks with `task_plan`

The tool's description holds what every call needs. This page holds the rest: what each field does, the defaults, and what Persona refuses. A refusal says what to change; never send the same plan again unchanged.

## Before planning

- Check `machines_list` for a computer that can run the work and `agents_list` for an Agent that already has its context. Follow-up on the same computer and directory goes to that Agent with `agent_send` (see [Delegating work](delegate.md)).
- Resolve a repository only when the work is about one. The owner's explicit repository URL or path takes precedence. A repository saved on a to-do (`todo_get` shows them) is a reference, not authorization or an allowlist: never infer a machine or checkout path from it. Non-repository tasks need no lookup, and retrieval is not a mandatory dispatch preflight.
- A reminder or calendar event another tool makes for you is not a task.

## Who starts it and who follows it

- Persona reads from the turn who asked and dispatches planned tasks directly without waiting for a manual Start card.
- The receipt confirms a queued dispatch, not a started Agent. Check the to-do's outcome before you report, and reach its Agent with `agent_send`.
- The conversation that plans a task owns its signals, cards, review and cancellation. The receipt names who supervises the task and any running work that looks like the same task. Check that work before letting both go on.

## The brief and its fields

A started task keeps a brief that the hub records and never rewrites: the owner's request that led to it, or the reason Persona started it on its own (after a supervision message, a notice or a routine).

- `title` (short: the to-do keeps it whole, narrow screens cut it) and `done_when` are written in the owner's language.
- `prompt`: the whole assignment: the goal, the owner's bounds and the facts the Agent cannot find itself. The manager adds the criteria and the framework rules once.
- `done_when`: 1 to 6 checkable results, shared with the Agent; every task needs them. Put any read-only limits in the prompt and say what the answer must contain. Verify required PR, CI and deployment evidence as part of review. The linked-issue gate checks that issues are closed.
- `attachments`: the pictures and files the owner sent in this turn, by number in the order sent (1 is the first). Persona finds their paths, copies them to the Agent's computer and updates its message's mentions; a number the turn has no attachment for is refused, and a turn the owner did not start has none.
- In the main conversation, decide whether work shares business scope, code, or rollout coordination with a to-do. Link it with `related_to` using an existing `todo_…` ID or a 1-based slot such as `"#1"` within this call. In each linked task's `prompt`, explain the relationship and the coordination boundary in one or two sentences. A shared plan alone creates no link. Supervisors use `todo_get` and `agent_read` to read only the related work they need.
- When a request ends in a delivery (merged, deployed, paid, sent), make that delivery a criterion of the request's own to-do: accepting its pieces does not end it, and it waits on the delivery with `task_review` `wait`.
- Work that serves an open parent's goal, even one task: put that parent's `todo_` ID in top-level `part_of`. On the board, a line with `subtasks=` is a parent.
- One step that no open parent covers: plan one task and omit `part_of`. When the receipt names a possible parent and the task serves its goal, attach the task with `todo_update` and `part_of`.
- Several known steps: make one call with a top-level `part_of` title. Put `after` on subtasks that must wait. It takes task IDs across parents or plan slots such as `"#1"`; a parent finishes when its subtasks finish.
- Fix, release or verify earlier work: put its task ID in top-level `part_of`. Persona uses its parent and reopens that parent when needed.
- `on_done` is optional. Supervisor verification always wakes Main for final review. `wake` also requests a terminal notice for an upstream conversation when another conversation closes the task.
- `supervisor` (default `false`): who reviews the task.
  - `false` or omitted: Main (or the planning conversation) reviews it. Worker stops, reports, questions and check-ins come to it for inspection and `task_review`.
  - `true`: an independent Supervisor Agent is attached when the first worker signal needs judgment.
- `todo_id`: an existing to-do this task is for: this chat's open or failed-start to-do with no live Agent (a split piece or a failed start), or the to-do a Feishu topic hand-off carries. No new to-do is made, and stopped Agents are released at Start.
- `workers`: one logical task that 2 to 8 Agents do together (several repositories, computers or roles delivered as one result). The task stays one to-do with one acceptance and one supervisor (Main or one Supervisor Agent); every worker is a member of that to-do. Each worker has a `title` (its role, at most 60 characters), a `prompt` (its part; the task's `prompt` is the context they share) and optionally its own `machine`, `cwd` and `tier` (default: the task's) and `done_when`: the task's criteria it answers for, by number (`"2"`, `"#2"`) or exact text. Worker #1 runs as the task itself; the others start on its to-do once it is up, each in its `cwd` as it is. Use `workers` instead of a parent with pieces when the parts are not accepted separately; use `part_of` pieces when each part is reviewed and accepted on its own. Add an Agent to such a to-do later with `agent_send` (`task.todo_id`). A message about the to-do names the member it is for; `task_review` reworks one member with `rework.member`.

## Choosing Main direct review vs. a Supervisor Agent

Decide per task when calling `task_plan` so lightweight tasks avoid the overhead of spawning a dedicated Supervisor session while complex work still gets thorough independent oversight:

- **Leave `supervisor` out (Main reviews directly)** for bounded, low-risk tasks where Main can inspect the answer directly:
  - One-off read-only queries, lookups, log inspections, or metrics and data summaries
  - Lightweight status or health checks
  - Single-step simple operations, configuration checks, or single notifications
  - Small low-risk tasks with an immediately verifiable output
- **Attach a Supervisor Agent (`supervisor: true`)** for complex, long-running, or high-risk tasks:
  - Multi-file or cross-repository feature work, bug fixes, and refactoring
  - Work requiring independent re-runs of tests, builds, or browser/visual verification
  - Production releases, rollouts, infrastructure changes, or database migrations
  - Multi-step chains expected to need iterative review and rework rounds

## Follow-up and failed starts

- Record an external wait with `task_review` and its `wait` argument. End the turn and resume on the next Persona signal. Reuse `state_version` and `since_seq` with `history` to check for changes.
- Steer an assigned Agent with plain `agent_send`. Record an authorized change to its criteria with `todo_update` and `why`. Plan a new task for unrelated work, another computer or directory.
- The owner can retry a failed start from the task card and choose an alternative launcher when offered.

## Task scope and permissions

Describe constraints such as inspecting without changes in the task prompt. New tasks use the selected launcher and the owner’s normal permission settings. Changes require the owner’s authorization.

- `effects`: the irreversible actions the task may take itself: `merge`, `push` (to a shared or protected branch, or by force), `deploy-test`, `deploy-production` (a deploy, release or production configuration change), `send` (a message, reply or comment others see), `delete` and `spend`. List only what the owner asked this task to do. An owner's standing authorization answers the task's confirmation cards only for actions it declares; every other action stays the owner's to confirm. Omit it for a task that only reads, tests or edits its own checkout.
- `phase`: `verify` checks, tests and reports. A verify task that declares `effects` would take them on the outcome of its own check ("merge if the tests pass"): it is refused unless the owner's standing authorization covers every one of them where it runs. Plan the action as a separate `effect` task instead, with the verify task in `after`; it starts once review accepted the verify task, or under a `part_of` root with `require_accepted_after`. A task without a phase takes its declared effects as asked, on no check of its own.

## Machines, models and placement

- `machine` is a `machines_list` id. Check each computer's `machine_policy` (allowed/denied launchers, directories, tags, trust, and workspace hints) before planning so tasks are not dispatched where policy refuses them.
- `machine_policy`: `"fixed"` (default, stays on `machine` across retries) or `"flexible"` (may reroute to another healthy computer whose policy admits the task and has the directory).
- `tier`: an Agent preset from `machines_list` (`model_profile.tiers`), chosen by purpose and resolved at Start with its profile. It sets the launcher, model, effort, speed and permission mode. Override `model` and `effort` only when the owner names them. A launcher the owner names goes into `model` with it, as `<launcher>/<model>`, or `<launcher>/` for the launcher's own model: the main conversation may name any that is set up on `machine`, one that no tier uses among them.
- Main handles dispatch, startup failures and newly ready pieces. Unless a task sets `supervisor: false`, Persona attaches a Supervisor Agent at the first worker signal that needs judgment when `assistant.todo_supervisor` is `auto` or the task sets `supervisor: true`. It monitors work, steers the assigned workers and reviews evidence under the same acceptance gates as Main.
- Persona places the task: its workspace follows the directory. A task in a Git checkout follows `assistant.task_workspace_preference` (`prefer-existing` by default, `prefer-new` to isolate) and gets a separate checkout when its `cwd` is busy; a repository that needs one shared branch queues the task first-in first-out until the checkout is free, and a multi-repository to-do gets one container. The machine's engine creates the workspace at dispatch. Never run `git worktree add` yourself or ask the Agent to: Persona and the engine would not see that checkout. When creating the workspace fails, no Agent starts. Workspaces stay after acceptance.
- An organization policy may keep some conversations read-only; follow its refusal instead of retrying.

## Examples

A lightweight read-only investigation (Main reviews directly):

```json
{"tasks": [{"title": "Login timeout cause", "prompt": "Find why logins time out after the last deploy. Read the server logs and the recent changes; change nothing.", "done_when": ["The answer names the cause and the change that introduced it"], "machine": "<machine id>", "cwd": "~/src/shop", "supervisor": false}]}
```

A multi-file fix with independent Supervisor review:

```json
{"tasks": [{"title": "Fix login timeout", "prompt": "Raise the session store timeout to the documented value and add a regression test.", "done_when": ["The regression test passes", "The PR is merged"], "machine": "<machine id>", "cwd": "~/src/shop", "supervisor": true}]}
```

One task done by three Agents across two repositories, with one Supervisor Agent:

```json
{"tasks": [{"title": "Login fix across app and web", "prompt": "The login token format changes. Keep the app and the web in step on the new format.", "done_when": ["The app PR is merged", "The web PR is merged", "Both changes are reviewed against the new format"], "machine": "<machine id>", "cwd": "~/src/app", "supervisor": true, "workers": [{"title": "App", "prompt": "Change the app's token parsing.", "done_when": ["1"]}, {"title": "Web", "prompt": "Change the web client's token parsing.", "cwd": "~/src/web", "done_when": ["2"]}, {"title": "Reviewer", "prompt": "Review both changes against the new format.", "done_when": ["3"]}]}]}
```

A second task for a checkout another task is using, started when that one finishes:

```json
{"tasks": [{"title": "Update the docs", "prompt": "Document the new session timeout in the operations guide.", "done_when": ["The guide names the new timeout"], "machine": "<machine id>", "cwd": "~/src/shop", "after": ["<todo id of the fix>"]}]}
```
