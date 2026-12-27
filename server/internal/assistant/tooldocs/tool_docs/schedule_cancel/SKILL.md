---
summary: Permanently remove a scheduled follow-up or routine by its id from list_followups.
---

# `schedule_cancel`

Use `schedule_cancel(id)` to delete a scheduled follow-up or recurring routine permanently.

## When NOT to use

- **If the owner only wants to pause temporarily**: use `schedule_update(id, enabled: false)` instead so configuration and state are preserved.
