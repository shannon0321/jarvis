---
summary: Addressing internal sessions, external peer:<id> cards/skills, and xa2a_ artifacts with bounded cursors in a2a_read.
---

# `a2a_read`: targets and pagination

- `session_id` (required):
  - Internal peer: session ID or `persona://session/<machine_id>/<session_id>`.
  - External peer: `peer:<id>` (short card), `peer:<id>#skill:<sid>` (one skill), `xa2a_...` (delegated task state), or `xa2a_...#artifact:<aid>` (one artifact).
- `machine_id`: only when an internal `session_id` exists on multiple computers.
- `turns`: recent turns to include (default 2, max 10, returned oldest first).
- `max_bytes` (4–65536), `view` (`"head"` | `"tail"`), `cursor` (pass returned `next_cursor` with the same `view` and target).
