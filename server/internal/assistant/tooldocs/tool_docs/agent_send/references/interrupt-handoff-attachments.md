---
summary: Control-only interrupts, handoffs for commit verification, owner attachments, dialogs, and stopping an Agent.
---

# `agent_send`: interrupt, handoff, attachments, and dialogs

## Interrupting (`interrupt: true`)

- **Stop without sending a prompt**: pass `interrupt: true` and omit `text` (or pass `""`). Main uses `session_id`; supervisors use `todo_id` (and `member` if needed). Pending queued messages are cancelled and counted in the receipt.
- **Stop and redirect**: pass `interrupt: true` together with `text`. Completed work stays intact.
- **Forbidden combinations**: `interrupt: true` cannot be combined with `task`, `handoff`, `model`, `effort`, or `attachments`.

## Hand-offs (`handoff`)

Hand a supervised to-do whose Agent has stopped (`handoff.todo_id`) to a running Agent on another open supervised to-do (`handoff.receiving_todo_id`, targeted via this call's `session_id`) to check a commit:

```json
{
  "session_id": "reviewer-session-id",
  "text": "Review commit a1b2c3d4 for race safety and missing tests.",
  "handoff": {
    "todo_id": "todo_author12345678",
    "receiving_todo_id": "todo_review12345678",
    "head": "a1b2c3d4e5f67890a1b2c3d4e5f67890a1b2c3d4",
    "check": "Verify race safety and regression coverage",
    "until": "36h"
  }
}
```

- `head` is the full commit SHA; `check` is <=200 chars; `until` is a duration (`1m` to `30d`, e.g. `36h`) or RFC 3339 timestamp. Omit `task`.

## Attachments (`attachments`)

- Pass 1-based indices (up to 8) of files/images the owner attached in the current turn. Persona locates and copies them to the Agent's computer and updates mentions automatically. Refused if the index does not exist or the owner did not start the turn.

## Dialogs and closing

- Simple "Enter to continue" prompts are dismissed automatically; any option/permission dialog refuses delivery (`dialog_open`) — resolve with `interaction_answer` or escalate to the owner.
- Only `/exit` or `/quit` (alone, no attachments) stops a running Agent while keeping its tab. Never close an Agent belonging to another conversation's task without owner approval.
