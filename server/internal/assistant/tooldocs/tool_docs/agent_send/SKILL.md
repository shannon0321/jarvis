---
summary: Message, steer, interrupt, attach files, update model/effort, or hand off a commit review to an existing Agent or conversation.
shared_topics:
  - context-policy
  - dispatch-shapes
  - conversations
---

# `agent_send`

Use `agent_send` to talk to a coding Agent on your open task, or to an assistant conversation. It never hands out work: that is `task_plan`, which names an existing Agent in `agent`.

## When to use

- Steering or answering an Agent on your open task with plain `text`.
- Stopping an active turn without submitting a prompt (`interrupt: true`, omit `text`), or interrupting and immediately sending new instructions (`interrupt: true` + `text`).
- Updating an idle Agent's approved `model` and/or `effort` in place (omit `text`).
- To change `context_policy`, send the approved token counts alone to a stopped Agent. Omitted limits stay pinned. Wait for the receipt before sending work.
- Handing a stopped supervised to-do to another running Agent for commit review (`handoff`).
- Relaying text to another Persona conversation (`session_id` from `agents_list(kind: "conversations")`, `text` only).
- From a shared room, use `session_id: "main"` with brief facts when an update unblocks work or needs Main's action. This one-way notice carries no owner authorization. Send it once and keep Main's context private.

## When NOT to use

- **Not to hand out work**, new or follow-up: use `task_plan` with `agent`.
- **Not to have another Agent join a to-do or take it over**: use `task_plan` with `todo_id` and `agent`.
- **Not to change existing `done_when` criteria**: use `todo_update(id, done_when, why)`.
- **Not to answer an Agent's waiting card**: use `interaction_answer` for your own card. Send decisions to your direct report only.

## Common pitfalls

- **A plain message to an Agent whose last task is closed reopens that to-do.** Plan new work instead.
- **A stopped Agent on your open task is resumed** with its context. `stop=user` requires the owner's Resume button.
- **Control-only interrupt**: `interrupt: true` with empty/omitted `text` stops the turn and cancels queued input without sending a prompt. Never combine `interrupt: true` with `handoff`, `model`, `effort`, `context_policy`, or `attachments`.
- **Unconfirmed delivery**: check `agent_read` before re-sending identical words.
