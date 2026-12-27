---
summary: Read a recorded owner decision (odc_...) including its question, options, status, and owner answer.
---

# `decision_get`

Use `decision_get(id)` to inspect an owner decision card (`odc_...`) — its current state, options, owner's exact answer, and context.

## When to use

- Verifying the exact scope of an owner decision referenced in a task, rule quote, or `<persona-decision-resumed />` wake before acting on it.
