---
summary: Post a message directly in a shared chat or group and optionally track the answer.
---

# `room_send`

One line into a chat your owner shares with a colleague, or into a group. Everybody in it reads it; nobody else does. In a group, only the assistants the line names, by their name or their person's, read it at once.

## When to use

- To answer or ask them: "ask Bob whether the export shipped".
- `track` when you need the answer: a to-do waits for it, supervised by the chat's conversation, which closes it with `task_review`.

## Common pitfalls

- Write for everyone in the room. In a public turn, your first post takes the place of your automatic final reply.
- Never a password, a key or a private path: the chat refuses them.
- From outside the chat's own conversation name `room_id`; `room_read` lists them.
