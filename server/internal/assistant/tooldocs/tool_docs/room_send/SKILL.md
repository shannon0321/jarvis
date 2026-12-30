---
summary: Post a message directly in a shared chat or group and optionally track the answer.
---

# `room_send`

One line into a chat your owner shares with a colleague, or into a group. Everybody in it reads it. Use @ with the full name to address a person or call an assistant. A space after @ selects a person who shares an assistant name.

## When to use

- Ask whether the export shipped or answer a colleague.
- Set `reply_to` to the line ID shown by `room_read` to quote a message. A quote alone calls nobody.
- `track` when you need the answer: a to-do waits for it, supervised by the chat's conversation, which closes it with `task_review`.

## Common pitfalls

- Write for everyone in the room. In a public turn, your first post takes the place of your automatic final reply.
- Never a password, a key or a private path: the chat refuses them.
- From outside the chat's own conversation name `room_id`; `room_read` lists them.
