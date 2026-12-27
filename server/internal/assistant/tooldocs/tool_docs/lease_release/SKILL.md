---
summary: Release this session's held lease or withdraw its queued lease request.
shared_topics:
  - leases
---

# `lease_release`

Use `lease_release(lease_id)` immediately when you finish using a leased resource (or no longer need a queued slot) so Persona can wake the next waiter in FIFO order.
