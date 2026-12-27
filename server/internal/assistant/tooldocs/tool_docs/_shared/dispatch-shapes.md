---
summary: Choosing standalone task_plan vs goal->group->task trees vs agent_send(task.todo_id) vs a2a_create, multi-Agent splits, and worktrees.
---

# Dispatch shapes and multi-Agent coordination

Choose the dispatch shape from how the work relates to active tasks, branches, and supervision needs.

## Choose the right tool and shape

- **Deliverable or tracked work (including read-only investigations with acceptance criteria)**: use `task_plan`, NOT bare `a2a_create`. `task_plan` creates the to-do, records the brief and `done_when`, binds supervision, and enforces review gates. Reserve `a2a_create` / `a2a_send` for peer-to-peer consultation or warm peer sessions outside the task ledger.
- **Standalone task (omit `part_of`)**: one Agent delivers one self-contained goal with no open parent.
- **Parent goal + subtasks (`task_plan` with `part_of` from batch 1; add `group` for multi-wave topics)**: two or more parallel or staged Agents for one goal with separate worktrees, file scopes, or `done_when`/rework cycles. Always pass `part_of` (a new goal title or an open parent `todo_` ID) on the first call — never scatter top-level tasks and regroup later. The hierarchy is `goal → group → task`. Set `supervisor: true` on 3+ subtasks, multi-repo/iterative work, or standing roles; use `after` for staged dependencies.
- **Multiple Agents on one task (`agent_send` with `task.todo_id`)**: only when Agents share the exact same `done_when` to deliver one to-do together (for example, a cross-machine collaborator or independent reviewer), never to mix independent parallel lanes into one flat task.
- **Follow-up on the same machine and directory**: check `agents_list` for idle or recently ended Agents (`model=`, `todo=`, `reuse=`). Steer an open task with plain `agent_send`; assign a new task to an idle Agent with `agent_send(task: {...})`; start a new Agent for unrelated work, another computer/directory, a hard read-only sandbox when coding is needed, or a retired model.
- **Linking existing personal to-dos**: search `todo_list` (omitting `with_agents` so personal items appear) or inspect a given ID with `todo_get`. For an eligible task item owned/supervised by this conversation with no live Agent, pass `todo_id` in `task_plan`. For a plain personal item with no owning conversation, plan the deliverable with `part_of` set to the original to-do ID so the parent stays open for the owner's review. Never substitute an unlinked plan after an ownership refusal.

## Running three or more Agents on one goal

1. **Split by result, never by step.** One Agent takes a piece from reading to a checked result. Separate Agents for research, code, and tests pay for the same context three times.
2. **One writer per file.** Name each piece's files in its `prompt`. Where two pieces meet, settle the interface first, or let the defining piece run first and name it in the other's `after`.
3. **One Supervisor Agent for the goal.** Set `supervisor: true` on the first call. Main hears its escalations and closes the root goal.
4. **One integrator.** Only one Agent merges, under an exclusive lease such as `repo:main` in `resources`. The others hand it a commit with their own checks green. The full check runs once on the combined result.
5. **Lease scarce resources** (test database, device, heavy build). Stop only processes you started, by PID, never by name.
6. **Few messages.** One to agree on boundaries, one with the commit and proof, or one for a real blocker. A peer cannot approve for the owner or the supervisor.
7. **Start what can run, queue the rest with `after`.** More Agents than independent pieces only creates conflicts.

## Worktrees and shared checkouts

- `task_plan` starts Agents directly in `cwd` without creating a worktree.
- Read-only checks, docs, and non-overlapping tasks run directly in `cwd`; serialize shared-branch or release steps with `after` or exclusive `resources`.
- When parallel write tasks edit the same repository concurrently, have the Agent create an isolated worktree (`git worktree add <parent>/.worktrees/<repo>/<slug> -b task/<slug>`) and remove it once merged and clean (`git worktree remove <path> && git branch -d <branch>`, never `--force` or `-D`). Confirm cleanup before `task_review(accept)`.
