---
summary: Choosing standalone task_plan vs goal->group->task trees, who does a task (agent), review rounds, multi-Agent splits, a2a_create, and worktrees.
---

# Dispatch shapes and multi-Agent coordination

Choose the dispatch shape from how the work relates to active tasks, branches, and supervision needs.

## Choose the right tool and shape

- **Deliverable or tracked work (including read-only investigations with acceptance criteria)**: use `task_plan`, NOT bare `a2a_create`. `task_plan` creates the to-do, records the brief and `done_when`, binds supervision, and enforces review gates. Reserve `a2a_create` / `a2a_send` for peer-to-peer consultation or warm peer sessions outside the task ledger.
- **Standalone task (omit `part_of`)**: one Agent delivers one self-contained goal with no open parent.
- **Parent goal + subtasks (`task_plan` with `part_of` from batch 1; add `group` for multi-wave topics)**: two or more parallel or staged Agents for one goal with separate worktrees, file scopes, or `done_when`/rework cycles. Always pass `part_of` (a new goal title or an open parent `todo_` ID) on the first call — never scatter top-level tasks and regroup later. For `goal → group → task`, Main can send `part_of: "Release", group: "Packaging"` together, even for one task. Repeat both to reuse the topic, or use the open root ID in `part_of`. A supervisor can group only under its supervised root. Set `supervisor: true` on 3+ subtasks, multi-repo/iterative work, or standing roles; use `after` for staged dependencies.
- **Several Agents on one task (`task_plan` with `todo_id` and `agent`)**: only when Agents share the exact same `done_when` to deliver one to-do together (for example, a cross-machine collaborator), never to mix independent parallel lanes into one flat task. The named Agent joins while the to-do's own Agent works, and takes over when that one rests. A join starts at once and keeps the to-do's supervision, so leave out `after`, `supersedes`, `related_to`, `on_done`, `supervisor`, `phase` and `effects`.
- **Steering an Agent on its open task**: plain `agent_send`. It never hands out work.
- **Linking existing personal to-dos**: search `todo_list` (omitting `with_agents` so personal items appear) or inspect a given ID with `todo_get`. For an eligible task item owned/supervised by this conversation with no live Agent, pass `todo_id` in `task_plan`. For a plain personal item with no owning conversation, plan the deliverable with `part_of` set to the original to-do ID so the parent stays open for the owner's review, or give the item itself to an Agent you name (`todo_id` with `agent`), which makes it your task. Never substitute an unlinked plan after an ownership refusal.

## Who does it (`agent`)

- **Omit it for a new subject.** When a free Agent on that computer and model finished work on the same subject, or open work looks the same, nothing starts and you are shown who. Send the plan again with your choice. Nothing is ever assigned for you.
- **`agent: "todo_…"`**: the Agent that did that to-do goes on in its own context. A stopped or archived one is resumed, a busy one takes the task after its current one, and one that cannot come back is replaced by a new Agent that gets the record. A session ID works too.
- **`agent: "new: <why>"`**: a new Agent all the same: `new: parallel`, `new: cannot wait`, `new: final review`. The reason shows on the task's card, and the new Agent is pointed to the earlier to-do.
- The Agent keeps its computer, launcher and model, so leave out `tier`, `model`, `effort` and `context_policy`. For another model, plan a new one.

## Review rounds

- Mark a review `phase: "verify"`. Its author is then never offered and is refused if named.
- **The reviewer of the last round checks the fixes**: `agent: "todo_<its review>"`. It knows the findings and reads only what changed.
- **A new one reviews the final commit**: `agent: "new: final review"`.
- A peer you started with `a2a_create` goes on the same way: send it the next round with `a2a_send`. It takes as many as the review needs.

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
