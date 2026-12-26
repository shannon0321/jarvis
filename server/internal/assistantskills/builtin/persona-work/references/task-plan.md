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

## Choose the dispatch shape

- **Standalone task (omit `part_of`)**: one Agent delivers one self-contained goal with no open parent.
- **Parent goal + subtasks (`task_plan` with `part_of` from batch 1; add `group` for multi-wave topics)**: two or more parallel or staged Agents for one goal with separate worktrees, file scopes, or `done_when`/rework cycles. Always pass `part_of` (a new goal title or an open parent `todo_` ID) on the first call—never scatter top-level tasks and regroup later. Set `supervisor: true` on 3+ subtasks, multi-repo/iterative work, or standing roles; use `after` for staged dependencies.
- **Multiple Agents on one task (`agent_send` with `task.todo_id`)**: only when Agents share the exact same `done_when` to deliver one to-do together (e.g., cross-machine collaborator or independent reviewer), never to mix independent parallel lanes into one flat task.

## The brief and its fields

A started task keeps a brief that the hub records and never rewrites: the owner's request that led to it, or the reason Persona started it on its own (after a supervision message, a notice or a routine).

- `title` (short: the to-do keeps it whole, narrow screens cut it) and `done_when` are written in the owner's language.
- `prompt`: the whole assignment: the goal, the owner's bounds and the facts the Agent cannot find itself. The manager adds the criteria and the framework rules once.
- `done_when`: 1 to 6 checkable results, shared with the Agent; every task needs them. Put any read-only limits in the prompt and say what the answer must contain. Verify required PR, CI and deployment evidence as part of review. The linked-issue gate checks that issues are closed.
- A continuous role (a standing expert, a patrol or a seat that keeps reviewing) gets a `done_when` worded as continuous, never as one delivery: "Iterate in rounds until the owner ends this; each round delivers only what changed, verified, and a round with nothing new is one line saying so". Standing reviewers and monitors with no new findings or state change reply in one line (or skip redundant reports) and wake on events like `watch_register` (via `persona_call`) rather than blind polling. Such a task is never finished: after each round record `task_review` `wait` or `agent_send` the next round (`rework` is capped at 10 rounds), and do not accept or close it unless the owner ends it.
- `attachments`: the pictures and files the owner sent in this turn, by number in the order sent (1 is the first). Persona finds their paths, copies them to the Agent's computer and updates its message's mentions; a number the turn has no attachment for is refused, and a turn the owner did not start has none.
- In the main conversation, decide whether work shares business scope, code, or rollout coordination with a to-do. Link it with `related_to` using an existing `todo_…` ID or a 1-based slot such as `"#1"` within this call. In each linked task's `prompt`, explain the relationship and the coordination boundary in one or two sentences. A shared plan alone creates no link. Supervisors use `todo_get` and `agent_read` to read only the related work they need.
- When a request ends in a delivery (merged, deployed, paid, sent), make that delivery a criterion of the request's own to-do: accepting its pieces does not end it, and it waits on the delivery with `task_review` `wait`.
- Work that serves an open parent's goal, even one task: put that parent's `todo_` ID in top-level `part_of`. On the board, a line with `subtasks=` is a parent.
- To organize an open root goal into topics, pass its `todo_` ID in `part_of` and the topic title in top-level `group`. Persona creates or reuses the group even for one task. A group ID attaches directly, and follow-ups to a group's tasks stay in that group. The hierarchy is goal → group → task.
- Fix, release or verify earlier work: put its task ID in top-level `part_of`. Persona uses its parent and reopens that parent when needed.
- `on_done` is optional. `wake` tells the conversation above when the task ends without it: use it when you want to go on with something after a subtask that a Supervisor Agent closes.
- `supervisor`: `true` shares a Supervisor Agent already covering the task, or gives its parent (or standalone task) one. `false` or omitted follows the nearest explicit supervisor choice. See "Who supervises".
- `todo_id`: an existing to-do this task is for: this chat's open or failed-start to-do with no live Agent (a split piece or a failed start), or the to-do a Feishu topic hand-off carries. No new to-do is made, and stopped Agents are released at Start.

## Who supervises

A subtask's own supervisor, else its request's, else Main. One choice on the request covers all its subtasks, now and later. Change it at any time with `todo_update` and the to-do's `id`; the Agents at work are neither restarted nor told.

- `supervisor: "agent"`: a Supervisor Agent for the request. It takes the workers' stops, faults, questions and checks, verifies, sends back, and closes ordinary subtasks itself. Main hears its questions, what it may not close (see [Moving a task on](task-review.md)), starts that failed and what a finished subtask lets start.
- `supervisor: "main"`: Main takes it back. The answer says where each open subtask stands: check the delivered ones now, nobody is told of them again.
- On a subtask, `"main"` keeps that one with Main, `"agent"` gives it a Supervisor Agent of its own, `"parent"` (the default) follows the request.

A request with three or more tasks, or any long-running seat, gets `supervisor: true`. Main supervises only single tasks and tasks whose acceptance needs the Owner. Also choose `agent` when the owner asks, or for work across several repositories or many rounds of checks. From four open subtasks on, Persona chooses `agent` for a request by itself and tells the owner in one line; when they want it back, set `"main"`. A subtask whose model preset has a supervisor preset of its own stays with Main; the answer names it.

## Follow-up and failed starts

- Record an external wait with `task_review` and its `wait` argument. End the turn and resume on the next Persona signal. Reuse `state_version` and `since_seq` with `history` to check for changes.
- Steer an assigned Agent with plain `agent_send`. Record an authorized change to its criteria with `todo_update` and `why`. Plan a new task for unrelated work, another computer or directory.
- The owner can retry a failed start from the task card and choose an alternative launcher when offered.

## Task scope and permissions

New tasks use the selected launcher and the owner’s normal permission settings. Changes require the owner’s authorization.

- `effects`: the irreversible actions the task may take itself: `merge`, `push` (to a shared or protected branch, or by force), `deploy-test`, `deploy-production` (a deploy, release or production configuration change), `send` (a message, reply or comment others see), `delete` and `spend`. List only what the owner asked this task to do. An owner's standing authorization answers the task's confirmation cards only for actions it declares; every other action stays the owner's to confirm. Omit it for a task that only reads, tests or edits its own checkout.
- `phase`: `verify` checks, tests and reports. A verify task that declares `effects` would take them on the outcome of its own check ("merge if the tests pass"): it is refused unless the owner's standing authorization covers every one of them where it runs. Plan the action as a separate `effect` task instead, with the verify task in `after`; it starts once review accepted the verify task, or under a `part_of` root with `require_accepted_after`. A task without a phase takes its declared effects as asked, on no check of its own.

## Machines, models and placement

- `machine` is a `machines_list` id. Check each computer's `machine_policy` (allowed/denied launchers, directories, tags, trust, and workspace hints) before planning so tasks are not dispatched where policy refuses them.
- `tier`: an Agent preset from `machines_list` (`model_profile.tiers`), chosen by purpose and resolved at Start with its profile. It sets the launcher, model, effort, speed and permission mode. Override `model` and `effort` only when the owner names them. A launcher the owner names goes into `model` with it, as `<launcher>/<model>`, or `<launcher>/` to leave the model open: the main conversation may name any that is set up on `machine`, one that no tier uses among them.
- Main handles dispatch, startup failures and newly ready pieces, whoever supervises. A Supervisor Agent reviews evidence under the same acceptance gates as Main.
- Persona places the task: its workspace follows the directory. A task in a Git checkout follows `assistant.task_workspace_preference` (`prefer-existing` by default, `prefer-new` to isolate) and gets a separate checkout when its `cwd` is busy; a repository that needs one shared branch queues the task first-in first-out until the checkout is free, and a multi-repository to-do gets one container. The machine's engine creates the workspace at dispatch. Never run `git worktree add` yourself or ask the Agent to: Persona and the engine would not see that checkout. When creating the workspace fails, no Agent starts. Workspaces stay after acceptance.
- An organization policy may keep some conversations read-only; follow its refusal instead of retrying.

## Examples

A lightweight read-only investigation, which Main reviews:

```json
{"tasks": [{"title": "Login timeout cause", "prompt": "Find why logins time out after the last deploy. Read the server logs and the recent changes; change nothing.", "done_when": ["The answer names the cause and the change that introduced it"], "machine": "<machine id>", "cwd": "~/src/shop"}]}
```

A multi-file fix with independent Supervisor review:

```json
{"tasks": [{"title": "Fix login timeout", "prompt": "Raise the session store timeout to the documented value and add a regression test.", "done_when": ["The regression test passes", "The PR is merged"], "machine": "<machine id>", "cwd": "~/src/shop", "supervisor": true}]}
```

Two Agents across two repositories, under one Supervisor Agent:

```json
{"part_of": "Login token format", "tasks": [{"title": "App", "prompt": "The login token format changes in the app and the web. Change the app's token parsing.", "done_when": ["The app PR is merged"], "machine": "<machine id>", "cwd": "~/src/app", "supervisor": true}, {"title": "Web", "prompt": "The login token format changes in the app and the web. Change the web client's token parsing.", "done_when": ["The web PR is merged"], "machine": "<machine id>", "cwd": "~/src/web"}]}
```

A second task for a checkout another task is using, started when that one finishes:

```json
{"tasks": [{"title": "Update the docs", "prompt": "Document the new session timeout in the operations guide.", "done_when": ["The guide names the new timeout"], "machine": "<machine id>", "cwd": "~/src/shop", "after": ["<todo id of the fix>"]}]}
```
