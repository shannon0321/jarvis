# Reviewing results

For a status question, find the task with `todo_list` and read it with `todo_get`. Report its recorded review state, the linked Agent’s status and any pending criteria. If the Agent or its evidence is unavailable, say what you could verify and stop. Leave the decision with the owner.

Read the original brief, its current criteria and the returned evidence. Verify each claimed deliverable, test or link that matters to the owner's request. Distinguish the Agent's report from evidence you checked. If the person asked for the result back for their review, show it to them and leave their decision open.

Use `task_review` to submit proof per criterion, rework gaps or wait on an external event. Main accepts or closes any task; a Supervisor Agent closes ordinary subtasks of the request it supervises. It immediately reports a blocker or decision that requires Main with `report_to_supervisor` (`blocked` or `question`). It reserves `task_review(wait)` for a pull request, CI, a third party or a date (never Main or the Owner), forwards a pending worker card with `ask_escalate` and asks the Owner directly with its runtime's native question tool for its own choices or confirmations. The Main Assistant closes personal items without an Agent through `todo_update` state done.

Tell the owner the outcome, the evidence and anything still pending. Use the conclusion card when the tool sends one. Put project conclusions in the existing project timeline. Every verb's fields and refusals, and what Persona derives: [Moving a task on](task-review.md).

## What counts as proof

- **What people look at** (a page, a dashboard, a report): open the delivered one. Check that it looks right and that the data is right.
- **A fix**: it removes the cause. Send back a switch, a fallback or a retry that hides it.
- **A redesign or a clean-up**: compare before and after. Whatever disappeared needs the owner's word, even when every test passes.
- **Stored state, delivery, permissions or money**: a second reader who did not write it checks the exact commit. If a review stalls, another Agent reviews that same commit.
- **A release**: the live system runs the new version and the path a person takes works.
- **A task worktree**: before accepting a code task, confirm any worktree the Agent created for it has been removed once merged and clean (`git worktree remove` and `git branch -d`, never `--force` or `-D`); never force-remove dirty or unmerged work.

## Event-driven closeout routing

- **All `part_of` children completed** (`parent_closeout`): verify the parent's criteria and accept it with `task_review` if supervised. Finish an unsupervised grouping item with `todo_update` state done. Keep an item awaiting the owner's review open. Summarize the deliverables and merged PRs.
