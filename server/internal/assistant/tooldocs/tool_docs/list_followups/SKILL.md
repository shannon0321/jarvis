---
summary: List all scheduled follow-ups and recurring routines with their ids, schedules, targets, and next runs.
---

# `list_followups`

Use `list_followups` (no arguments) to inspect all active and paused scheduled follow-ups and recurring routines, including each task's `id`, cron/interval/one-off schedule, next run time, and last run status.

## When to use

- Before calling `schedule_update` or `schedule_cancel` to obtain the exact `id`.
- Before calling `schedule_followup` to avoid creating duplicate routines.
