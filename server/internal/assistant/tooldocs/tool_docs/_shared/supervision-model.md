---
summary: Main vs Supervisor vs Worker authority, verification proof standards, continuous/ongoing roles, and parent closeout.
---

# Supervision model and proof standards

## Who supervises and who closes

A subtask's supervisor is its own explicit choice, else its parent request's, else Main. Change supervision at any time with `todo_update(id, supervisor: "agent" | "main" | "parent")` without restarting running Agents.

- **Main**: dispatches top-level plans, handles startup failures and newly ready pieces, accepts or closes any task (root goals, tasks with declared irreversible `effects` or downstream effect tasks, tasks with open owner decisions), and reports final outcomes to the owner.
- **Supervisor Agent (`supervisor: true` / `"agent"`)**: handles workers' stops, faults, questions, and checks; reworks gaps; parks waits on external events; and closes ordinary subtasks of its supervised request via `task_review(accept)`. Escalates blockers or owner-only decisions to Main via `report_to_supervisor(blocked|question)` and worker cards via `ask_escalate`. Its own native questions go directly to the owner.
- **When to attach a Supervisor Agent**: always set `supervisor: true` for 3+ subtasks, multi-repo or iterative work, or any continuous/standing seat. From 4 open subtasks on, Persona attaches one automatically. Main supervises single tasks and tasks whose acceptance requires the owner directly.
- **Moving back to Main (`supervisor: "main"`)**: the reply shows where every open subtask stands; inspect already-delivered subtasks immediately because no second wake is sent for them.

## What counts as proof before `task_review(accept)`

Judge every task against its scoped brief and current `done_when` (`todo_get`), never by handovers or an Agent's unverified claims. Distinguish the Agent's report from evidence you checked yourself.

- **What people look at** (a page, dashboard, report): open the delivered artifact and verify both appearance and live data.
- **A bug fix**: verify it removes the root cause. Send back any switch, fallback, or retry that merely hides it.
- **A redesign or clean-up**: compare before and after. Any missing feature needs the owner's explicit word, even when tests pass.
- **Stored state, delivery, permissions, or money**: a second reader who did not write the code checks the exact commit SHA. If review stalls, have another Agent review that same commit.
- **A release**: verify the live system runs the new version and the real user path works.
- **Task worktrees**: confirm any worktree created for a code task was removed once merged and clean (`git worktree remove` and `git branch -d`, never `--force` or `-D`).

## Continuous / ongoing roles

- Standing experts, patrols, and ongoing review seats get a `done_when` worded as continuous (for example: "Iterate in rounds until the owner ends this; each round delivers only what changed, verified, and a round with nothing new is one line saying so").
- Standing monitors with no new findings reply in one line and wake on events (`watch_register`) rather than blind polling.
- After each round, use `task_review(wait)` or `agent_send` for the next round (`rework` is capped at 10 rounds). Never `accept` or `close` an ongoing task until the owner ends it.

## Event-driven closeout and progress reporting

- **`parent_closeout` (all `part_of` children done)**: verify the parent's own criteria and accept it with `task_review` if supervised, or finish an unsupervised grouping item with `todo_update(state: "done")`. Keep items awaiting owner review open. Summarize deliverables and merged PRs.
- **Status questions**: inspect `todo_list` / `todo_get` and `agent_read` without messaging the running Agent unless new direction is needed. Lead progress updates with what needs the owner.
