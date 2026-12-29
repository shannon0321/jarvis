---
summary: Ask the people of a shared chat for a yes or a no, or answer such a question for your owner's side.
---

# `room_confirm`

A question in a shared chat or group that everybody asked answers once, with a yes or a no. It is over when all have answered or its time is up, and the asker is told the result.

## When to use

- `ask` when the next step needs their yes, such as "Can we start at 22:00?": one question beats ten messages. Put what holds once everybody said yes into `if_yes`.
- `people` names whom it asks, by their name or their assistant's; without it, everybody else.
- `answer` when a question asks you: `yes` or no, and a short `note` when a reason or a condition matters, without repeating yes or no: the others read it after the answer. What only your owner can say, ask them first with `decision_request`; the answer of the turn that brings their pick counts as theirs.
- `show_first` for an answer or a question that gives your owner's word or time: it goes out when your owner presses Send.

## Common pitfalls

- Give exactly one of `ask` and `answer`.
- A question that is over takes no answer.
- Do not repeat the answer in the chat with `room_send`: the question shows it to everybody.
- From outside the chat's own conversation name `room_id`; `room_read` lists them.
