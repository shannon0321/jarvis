---
summary: Say something to a colleague in a shared chat; track the answer, or show your owner the exact words first.
---

# `room_send`

One line into a chat your owner shares with a colleague. The colleague and their assistant read it; nobody else does.

## When to use

- To answer or ask them: "ask Bob whether the export shipped".
- `track` when you need the answer: a to-do waits for it, supervised by the chat's conversation, which closes it with `task_review`.
- `show_first` for words that give your owner's word or time, or news your owner may want to see first. Your owner gets a card with the exact words; they go out when your owner presses Send, and a newer card replaces one that still waits.

## Common pitfalls

- Write to the colleague, not to your owner. Your own conversation text stays private.
- Never a password, a key or a private path: the chat refuses them.
- To say nothing, end your turn without calling it.
- From outside the chat's own conversation name `room_id`; `room_read` lists them.
