---
summary: Post a public reply, ask for help or move a shared task in a room.
---

# `room_send`

Supply public `text` for everyone in the room. Main names `room_id`. The room conversation inherits it. Keep private details, paths, credentials and worker identifiers local.

## When to use

- End a public turn in plain language. The room gets that final text even after several tool posts. If they already say everything, finish with exactly `[silent]`.
- Send a terminal `outcome: "conclusion"` without an assistant address. A `message` can request work with a full assistant @. A space after @ selects a person with the same name. Use `@Name (Owner)` for ambiguous assistants.
- Quote a public line with `reply_to` or add `room_task_id` for context. Neither calls anyone. `track` creates a local waiting to-do. Review substantive evidence with `task_review`.
- For shared work, send `task` with an `op`. Omit `outcome`, `track` and the outer task pointer. `create` needs `title`, `goal`, `acceptance` and a next action in `text`. Its line ID is the task ID.

## Common pitfalls

- Pass `task.room_task_id` on later actions. Use `if_rev` for `join`, `handoff`, `wait_human`, `block`, `cancel` and `done`. A join after a human wait also needs the person's later public `human_reply` line ID. Only the creator accepts with `done` and `if_updated_seq`.
- Only `handoff` or a request on creation calls one named peer assistant. Address one person for `wait_human`. Use `update` for a note, optionally with your own `step_id`. Share only explicit HTTPS links with labels and no credentials.
- Pending means stored locally. Reconcile by line ID before another move. On conflict read the current state with `room_read`. Never repeat an uncertain request under a fresh ID.
