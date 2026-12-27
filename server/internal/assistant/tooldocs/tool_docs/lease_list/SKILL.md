---
summary: Inspect active resource lease holders and FIFO wait queues.
shared_topics:
  - leases
---

# `lease_list`

Use `lease_list(key?)` to inspect who holds named leases and who is queued. Filter by exact `key` when known. Never poll `lease_list` in a loop while waiting for a queued `lease_acquire`.
