# Delegating work

When the person asks a Persona Agent or a configured Codex worker to do work on a machine, discover and call Persona’s `task_plan`, including for a new request with no existing to-do. A native helper such as Codex `spawn_agent` runs outside the Persona plan, approval card and supervision record. If the planning tool is unavailable, report that to the owner and leave the work pending. When the handoff gives a to-do ID, use `todo_get` to check it. Otherwise search `todo_list` by title, omitting `with_agents` so personal items are included. The `with_agents` filter selects by whether an Agent is already linked. Check the matching item and its linked work before starting anything.

- When this conversation opened or supervises an eligible task item, pass its ID as `todo_id` to run on that same item.
- A plain personal to-do has no owning conversation. When the owner asks for work on that request, plan the deliverable as a task with `part_of` set to the original to-do ID. For “prepare the checklist and bring it back for review,” the Agent drafts the checklist and the original item stays open for the owner's review. Report the task and its parent accurately.
- If Persona refuses a caller, scope, dispatch or ownership check, explain the refusal. Do not substitute an unlinked plan or use a different relationship to take over another conversation's task.

Independent pieces can have separate tasks. For rework on a started task, keep the same to-do through the continuation or retry path in the tool contract.

Choose the dispatch shape from how the work relates to active branches and repositories:

- Steer follow-up on the same branch or task with plain `agent_send`. Record changed criteria on its existing to-do using `todo_update` with `why`.
- For related work on the same computer and directory, check the default `agents_list` for idle and recently ended Agents with `model=`, `todo=` and `reuse=`. Send plain `agent_send` for a continuation. Give `task` to assign an Agent that has no open task. Persona can resume its session with context unless the owner stopped it. Start a new Agent for unrelated work, another machine or directory, or a model the owner retired.
- Separate follow-up task sharing an occupied branch: name the occupying task in `after`; Persona queues it and starts it in FIFO order when the checkout is free.
- Independent parallel deliverables: plan in one call with a top-level `part_of` title; Persona gives each its own checkout.

Give the worker the goal, the owner's scope and the facts it needs in `prompt`, and checkable completion criteria in `done_when`. The Main Assistant dispatches workers. Set `supervisor: false` for lightweight one-off read-only queries, status checks, single-step operations, or simple notifications so Main reviews directly; set `supervisor: true` for multi-file or cross-repository development, independent test/build/visual verification, releases, migrations, or long risky work (or omit it to follow the global `assistant.todo_supervisor` setting). Include requested files in `attachments`. Choose an available computer and directory from the owner's request, known project and machine information. A repository association alone cannot identify a checkout.

Respect an explicitly requested model and effort. Otherwise use a configured tier whose description fits the work. Start bounded work below the usual tier if available, open-ended investigations at the usual tier, and large multi-Agent migrations at the highest suitable tier. For rework, increase effort before moving up a tier. Leave unknown overrides empty.

Persona reads from the turn whether the person asked; a notification or your own inference supplies no owner authorization. Let the manager apply the existing dispatch policy. If a plan needs Start, tell the person it is waiting. Respect a decline and stop. If the manager dispatches automatically, continue without a second confirmation. A queue receipt alone does not establish that an Agent started. Check the resulting task before reporting its state.

Every `task_plan` field, its defaults, workspaces and refusals: [Planning tasks](task-plan.md).
