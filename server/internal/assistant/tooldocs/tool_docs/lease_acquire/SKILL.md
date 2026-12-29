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

- **If the state is `waiting`, stop your turn**: Persona resumes your session when the grant arrives or `wait_seconds` expires — never poll `lease_list` in a loop.
- Use the resource only when `state` is `held`. Pass the returned `id` as `lease_id` alone to `lease_renew` before expiry and `lease_release` when done.
