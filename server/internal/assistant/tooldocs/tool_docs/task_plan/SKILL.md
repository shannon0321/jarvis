---
summary: Dispatch coding Agents onto tracked, supervised tasks with explicit machine, cwd, and checkable done_when criteria.
shared_topics:
  - context-policy
  - dispatch-shapes
  - supervision-model
---

# `task_plan`

Use `task_plan` to dispatch one or more coding Agents on tracked deliverables (including read-only investigations or audits that must return verified findings).

## When to use

- Dispatching new coding, verification, deployment, or investigation deliverables that need a to-do, `done_when` criteria, supervision, and review.
- Splitting a multi-part goal into parallel or staged Agents under one parent (`part_of`, optional `group`, `after`, `resources`).
- Giving what follows to the Agent that already knows the subject (`agent: "todo_…"`), wherever that work ended.
- Going on with a to-do, open, finished or failed to start (`todo_id`).

For a shared goal, Main supplies `room_id` and a room conversation inherits its room. Use one batch-level `room_task_id` from `room_read` and a safe `public_title` per task. Only the public title and coarse state of each step leave this installation. A team on one to-do shares one step. Each installation supervises its own workers. The named holder joins on its first bound dispatch. Without a shared task ID, each room task keeps its own card.

## When NOT to use

- **Not for bare peer chat**: use `a2a_send` / `a2a_create` only for peer consultation or warm sessions outside the task ledger; never use bare `a2a_create` for tracked deliverables.
- **Not to steer an Agent on its open task**: use `agent_send`.
- **Not for personal reminders or un-delegated to-dos**: use `todo_create` or `schedule_followup`.
- **Not for one quick shell check**: use `machine_exec`.

## Critical rules and common pitfalls

- **Always pass explicit `machine` and `cwd`**: verify availability and `machine_policy` with `machines_list` first; never infer a checkout path from a repository URL alone.
- **Set `part_of` on batch 1 for 2+ tasks of one goal**: pass a new goal title or an existing open parent `todo_` ID. For `goal → group → task`, add `group` under an open root ID or, from Main, a goal title. A supervisor stays under its own root.
- Main's `task_plan` assigns a shared Supervisor Agent from three open pieces in a goal or group unless a choice already applies. Set top-level `supervisor: true` for earlier supervision or `false` to check the work yourself. Main accepts goals and owner-reserved pieces.
- **No auto-worktree**: `task_plan` starts directly in `cwd`. Only ask the Agent to create a git worktree when parallel write tasks edit the same repository concurrently.
- **Receipt means queued, not running**: check the resulting to-do state before reporting startup, and never retry an identical refused plan unchanged.
- **Owner model overrides**: pass `<launcher>/<model>` (or `<launcher>/` to pin only the launcher) in `model` only when the owner named one; otherwise pick a `tier` from `machines_list`.
- Use `tasks[].context_policy` for an approved window or automatic compaction trigger. Omit either count to inherit it. The supervisor resolves its launch separately.
- **Titles**: keep `title` short in the owner's language, with no model name or machine name.
