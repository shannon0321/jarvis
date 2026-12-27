---
summary: Edit an existing scheduled task in place (timing, prompt, enabled, target, model, or todo_id) using its id from list_followups.
shared_topics:
  - asking-the-owner
---

# `schedule_update`

Use `schedule_update(id, ...)` to edit an existing scheduled follow-up or routine in place without losing its history or state.

## When to use

- Pausing (`enabled: false`), resuming (`enabled: true`), changing timing (`at`/`every`/`cron`/`until`), updating `prompt`/`title`, or updating `agent_target`/`model`/`todo_id` on an existing task.

## When NOT to use

- **Not to create a brand-new schedule**: use `schedule_followup`.
- **Not to delete a schedule permanently**: use `schedule_cancel`.
- **Not without owner consent** when turning a one-off into a recurring job or changing recurring run cadence.

## Common pitfalls

- **Pass only changed fields**: omitted fields keep their existing values; pass `null` for `until` to clear an end time, or `""` for `todo_id` to detach a to-do.
- **`at`, `every`, and `cron` replace the timing mode together**: omit all three to leave timing untouched.
- **Moving out of chat is one-way**: `new_conversation: true` moves future runs to a dedicated chat; runs never move back into an existing chat.
- **Verify `before → after` and next runs** in the reply before confirming to the owner.
