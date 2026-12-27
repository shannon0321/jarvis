---
summary: Message, steer, interrupt, reassign, attach files, update model/effort, or hand off work to an existing Agent or conversation.
shared_topics:
  - context-policy
  - dispatch-shapes
  - conversations
---

# `agent_send`

Use `agent_send` to communicate with an existing coding Agent (live or resumable) or an assistant conversation.

## When to use

- Steering an Agent on your open task with plain `text` (omit `task`).
- Stopping an active turn without submitting a prompt (`interrupt: true`, omit `text`), or interrupting and immediately sending new instructions (`interrupt: true` + `text`).
- Assigning new supervised work to an idle/resumable Agent in the same directory (`task: {title, done_when, ...}`), or adding a collaborator sharing the exact same `done_when` (`task: {todo_id, ...}`).
- Updating an idle Agent's approved `model` and/or `effort` in place (omit `text`).
- To change `context_policy`, send the approved token counts alone to a stopped Agent. Omitted limits stay pinned. Wait for the receipt before sending work.
- Handing a stopped supervised to-do to another running Agent for commit review (`handoff`).
- Relaying text to another Persona conversation (`session_id` from `agents_list(kind: "conversations")`, `text` only).

## When NOT to use

- **Not to start a brand-new Agent from scratch**: use `task_plan` (or `a2a_create` for bare peer consultation).
- **Not to mix independent parallel workstreams onto one to-do**: use `task_plan(part_of)` instead of `agent_send(task.todo_id)`.
- **Not to change existing `done_when` criteria**: use `todo_update(id, done_when, why)`.
- **Not to answer an Agent's waiting card**: use `interaction_answer` or `ask_escalate`.

## Common pitfalls

- **Plain message to an Agent whose last task is closed reopens that to-do**: always pass `task` for genuinely new work!
- **Resuming a stopped Agent**: check `reuse=` in `agents_list` first. Stops not made by the owner (`exit`, quota, capacity) can resume; `stop=user` requires the owner's Resume button. Resumed Agents require `task` unless already on your open task (except Main waking the owner's own session during an owner-initiated turn).
- **Never repeat `done_when` inside `text`** when passing `task`: Persona appends the numbered criteria automatically.
- **Control-only interrupt**: `interrupt: true` with empty/omitted `text` stops the turn and cancels queued input without sending a prompt. Never combine `interrupt: true` with `task`, `handoff`, `model`, `effort`, `context_policy`, or `attachments`.
- **Unconfirmed delivery**: check `agent_read` before re-sending identical words.
