---
summary: Patching fields, switching timing modes, clearing values, and validating next-run changes in schedule_update.
---

# `schedule_update`: editing schedules safely

- Obtain `id` from `list_followups` first.
- Pass ONLY the fields changing; omitted fields are preserved, and a refused edit leaves the task unchanged.
- Timing replacement:
  - `cron`: switches to a 5-field cron routine (owner timezone, >=5m apart).
  - `every` (+ optional `at` for next run): switches to an interval schedule (5m–7d).
  - `at` alone: switches to a one-off.
  - Omit `at`, `every`, and `cron` to keep current timing.
- Clearing optional fields: `until: null` clears the end bound; `todo_id: ""` clears the linked to-do; `launcher: ""` follows Main again.
- `enabled: false` pauses; `enabled: true` resumes.
- Always check the returned `before → after` diff and next scheduled runs against the owner's request.
