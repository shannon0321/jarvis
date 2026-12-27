---
summary: Mark one or more Inbox items as handled, archived, or open with a triage note and linked task IDs.
shared_topics:
  - inbox-triage
---

# `inbox_mark`

Use `inbox_mark(state, item_id? | item_ids?, triage_note?, handled_by?, linked_todo_id?, linked_a2a_task_id?)` to record how Inbox items were settled (`handled`, `archived`, or `open`).

## Common pitfalls

- Always include a crisp 1-line `triage_note` (<=500 chars) for the owner and link `linked_todo_id` or `linked_a2a_task_id` when work was delegated.
- When batch-marking via `item_ids` (up to 50), check the response for any failed item IDs.
