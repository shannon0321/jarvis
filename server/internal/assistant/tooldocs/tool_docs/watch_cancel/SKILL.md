---
summary: Cancel one pending condition watcher registered by this session without waking it.
---

# `watch_cancel`

Use `watch_cancel(watch_id)` to remove a pending condition watcher that is no longer needed (for example, because the task changed direction or already completed).

## Common pitfalls

- Obtain `watch_id` from `watch_register` or `watch_list`; you can cancel only watchers owned by your session.
- Cancelling suppresses future wakes cleanly without triggering a turn.
