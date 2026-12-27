---
summary: Acquire a named shared-reader or exclusive-writer lease on a contested resource.
shared_topics:
  - leases
---

# `lease_acquire`

Use `lease_acquire(key, mode, ttl_seconds?, wait_seconds?)` to coordinate access to a shared mutable resource (such as `repo:main`, a test DB, or a build/deploy lock).

## When to use

- Before merging to a shared branch, deploying, or using an exclusive test resource shared with other Agents (`mode: "exclusive"`).
- Before reading a resource that must stay stable while you inspect it (`mode: "shared"`).

## Common pitfalls

- **If the response says queued, stop your turn**: Persona resumes your session when the grant arrives or `wait_seconds` expires — never poll `lease_list` in a loop.
- **Always release with `lease_release(lease_id)`** when done, and renew long holds via `lease_renew(lease_id)` before `ttl_seconds` elapses.
