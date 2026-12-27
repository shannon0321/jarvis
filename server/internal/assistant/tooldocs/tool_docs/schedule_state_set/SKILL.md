---
summary: Persist compact carryover state for the next run of a fresh_each_run scheduled task.
---

# `schedule_state_set`

Use `schedule_state_set` inside a scheduled run (or a later turn handling its background task report) to save the compact state note that Persona passes into the next `fresh_each_run` trigger.

## Common pitfalls

- Pass the exact run key given in the scheduled run's prompt.
- State commits once the run completes without error; keep the note concise (only cursors, IDs, or deltas needed by the next run).
