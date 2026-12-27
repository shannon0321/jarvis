---
summary: Record one verdict (accept, rework, wait, close) or structured verification probe on a supervised to-do.
shared_topics:
  - supervision-model
  - asking-the-owner
---

# `task_review`

Use `task_review` to advance, send back, park, verify, or close a supervised to-do. Pass `todo_id` plus ONE verdict (`accept`, `rework`, `wait`, or `close`) and/or `verification` probes.

## When to use

- Accepting a task after independently verifying every `done_when` criterion (`accept`, optionally with `verification`).
- Sending concrete gaps back for rework (`rework`), then delivering instructions via `agent_send` or `task_plan(todo_id)`.
- Scheduling the next check or parking on an external blocker such as PR review, CI, or release (`wait`).
- Closing an impossible (`cannot`) or duplicate/unwanted (`unwanted`) task (Main only, `close`).
- Recording a standalone fingerprint-pinned check (`verification` alone, leaving the task open).

## When NOT to use

- **Not for unsupervised personal to-dos or concerns**: close those with `todo_update(id, state: "done")`.
- **Not to finish an ongoing/continuous role after one round**: use `wait` or `agent_send` for the next round; never `accept` or `close` until the owner ends it.
- **Not for a Supervisor waiting on Main or the Owner**: report blockers/questions via `report_to_supervisor(blocked|question)` and leave the task for Main's reply — do not call `task_review(wait)`.
- **Not to change `done_when` criteria**: edit criteria with `todo_update(id, done_when, why)`.

## Critical rules and common pitfalls

- **Read `todo_get` first after any spec change**, and read the worker's reply (`agent_read`) after owner input before steering.
- **Match current 1-based criterion numbers**: stale numbers from an edited `done_when` list are refused.
- **Confirm clean worktree removal** before accepting a code task that created a git worktree.
- **Rework cap**: 3 consecutive stalled rounds (`repeated_error`) or 10 total rounds are refused — escalate, accept as-is if low-value nitpicks, or close instead.
- **Before accepting a piece that needs owner sign-off for the next step**, wake Main on the open parent with `report_to_supervisor(kind="question", todo_id=...)`. Give the decision and your recommendation. Proof and progress alone do not ask Main.
- Stop after `accept` or `wait` unless another task needs attention.
