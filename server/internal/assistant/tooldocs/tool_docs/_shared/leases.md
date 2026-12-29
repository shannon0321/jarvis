---
summary: Shared reader and exclusive writer lease protocol, FIFO queuing, renewal, and release across cooperating Agents.
---

# Named resource leases (`lease_*`)

Use named leases when multiple Agents compete for a scarce or mutable resource such as a shared branch (`repo:main`), a test database, a physical device, or a heavy build slot.

## Protocol

1. **Choose a shared canonical key**: every cooperating Agent must use the exact same `key` string (for example `repo:main`, `release:hub`, `db:integration`).
2. **Select the right mode**:
   - `mode: "shared"` for concurrent readers (multiple shared holders may run at once; exclusive writers wait).
   - `mode: "exclusive"` for a single writer or integrator (waits until all current shared/exclusive holders release).
3. **Inspect contention**: call `lease_list` (optionally with `key`) to see active holders and the FIFO queue before acquiring or debugging a wait.
4. **Acquire and wait cleanly**: call `lease_acquire(key, mode, ttl_seconds?, wait_seconds?)`.
   - If the response shows `state: "held"`, proceed with the resource.
   - If the response shows `state: "waiting"`, **stop your turn and do not poll**. Persona wakes your session automatically when the lease is granted or `wait_seconds` expires.
5. **Renew long work**: pass the returned `id` as `lease_id` for renewal and release. Call `lease_renew(lease_id)` without a TTL before `ttl_seconds` expires to extend the grant by its original TTL. If a lease has already expired, do not keep using the resource — call `lease_acquire` again.
6. **Always release**: call `lease_release(lease_id)` as soon as you finish (or to withdraw from the queue) so the control plane can wake the next queued waiter immediately.

## `task_plan` integration

For multi-Agent plans, declare `resources: [{"key": "repo:main", "mode": "exclusive"}]` on the integrating task in `task_plan` so Persona serializes access deterministically without manual coordination messages.
