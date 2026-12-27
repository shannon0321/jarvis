---
summary: Extend an active lease held by this session by its original TTL.
shared_topics:
  - leases
---

# `lease_renew`

Use `lease_renew(lease_id)` to extend an active lease you hold by its original TTL before it expires.

## Common pitfalls

- Renew BEFORE expiration; once expired, another waiter may already hold the resource — call `lease_acquire` again instead of continuing without a valid grant.
