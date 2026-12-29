---
summary: Inspect active condition watchers registered by this session, their last observations, and state hashes.
---

# `watch_list`

Use `watch_list` (no arguments) to list all active watchers registered by the current session, including each watcher's `id`, last observed state, and state hash.

## When to use

- Checking whether a watcher is already active before registering a duplicate with `watch_register`.
- Passing the returned `id` as `watch_id` to `watch_cancel`.

## When NOT to use

- **Not in a polling loop**: `watch_register` wakes your session automatically when the condition matches or times out.
