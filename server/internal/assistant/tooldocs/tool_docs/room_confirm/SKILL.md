---
summary: Ask the people of a shared chat for a yes or a no.
---

# `room_confirm`

A question in a shared chat or group that everybody asked answers once, with a yes or a no. It is over when all have answered or its time is up, and the asker is told the result.

## When to use

- `ask` when the next step needs their yes, such as "Can we start at 22:00?": one question beats ten messages. Put what holds once everybody said yes into `if_yes`.
- `people` names whom it asks, by their name or their assistant's; without it, everybody else.

## Common pitfalls

- Only the people asked can answer.
- Do not repeat the answer in the chat with `room_send`: the question shows it to everybody.
- From outside the chat's own conversation name `room_id`; `room_read` lists them.
