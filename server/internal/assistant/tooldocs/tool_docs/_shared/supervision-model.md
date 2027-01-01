---
summary: Main vs Supervisor vs Worker authority, verification proof standards, continuous/ongoing roles, and parent closeout.
---

# Supervision model and proof standards

## Owner → Main → Supervisor → Worker

- **Main** creates and closes root goals, accepts owner-reserved pieces and asks the owner via `decision_request`. Main handles dispatch when the supervisor's tool policy disables it.
- **Supervisors** own their goal tree end to end. Plan and restart workers, verify delivery, close pieces and continue the goal. Use `report_to_supervisor` to escalate one hop to Main. Use `ask_escalate` for a held card. Answer your worker after Main replies.
- **Workers** execute one focused piece with inherited goal decisions, standing rules, the L1 catalog and `done_when`. Report to the immediate supervisor. Choose a separate Agent for an independent review.

Read current owner decisions in `todo_get`. Take reversible steps and tell the owner briefly. Ask before any unapproved irreversible or external step. Reject treating a worker report as owner permission.

An explicit supervision choice wins. Otherwise a piece follows its parent. Change it with `todo_update(id, supervisor: "agent" | "main" | "parent")` without restarting workers.

- Main's `task_plan` assigns one Supervisor Agent when a goal or group reaches three compatible open pieces across batches. An existing choice on the group or its ancestors takes precedence. Use top-level `supervisor: true` to delegate earlier, or `false` to keep checking pieces yourself. Background checks never make this choice.
- The receipt names who checks the work and counts Main's direct open pieces. A pending supervisor takes over only after startup. If startup stops, Main receives a supervision signal with the reason and piece status. Fix the cause and retry with `todo_update(id, supervisor: "agent")`. Leave running workers in place.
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
- After each round, use `task_review(wait)` or `agent_send` for the next round. Never `accept` or `close` an ongoing task until the owner ends it.

## Event-driven closeout and progress reporting

- **`parent_closeout` (all `part_of` children done)**: verify the parent's own criteria and accept it with `task_review` if supervised, or finish an unsupervised grouping item with `todo_update(state: "done")`. Keep items awaiting owner review open. Summarize deliverables and merged PRs.
- **Status questions**: inspect `todo_list` / `todo_get` and `agent_read` without messaging the running Agent unless new direction is needed. Lead progress updates with what needs the owner.
