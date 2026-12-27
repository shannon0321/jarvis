---
summary: Incremental cursor reads, bounded byte windows, head/tail views, and avoiding duplicate or oversized reads.
---

# Bounded reads and cursors

Persona read tools return bounded slices so large transcripts, command logs, or knowledge pages do not flood model context.

- **Byte windows (`max_bytes`, `view`, `cursor`)**: used by `a2a_read`, `machine_exec`, `persona_settings`, and `knowledge_read` (`cursor`). Request `view: "tail"` for recent output or errors and `view: "head"` for headers/summaries. Pass the returned `next_cursor` with the exact same `view` and target (`machine`, `session_id`, `ref`, or `key`) to continue without re-running the underlying command or query.
- **Incremental transcript reads (`agent_read`)**:
  - Pass `brief: true` when you only need the latest reply and read metadata; add `full: true` to read that reply whole.
  - Echo `reply_version` to check whether anything changed before pulling more text.
  - Pass the previous `next_seq` as `since_seq` with `history` to fetch only new entries; omit `since_seq` after a session reset or compaction.
- **To-do state versions (`todo_get`)**: echo `state_version` to read only what changed since your last check; pass `criterion` (1-based) to inspect a single criterion.
- **Never re-run a command just to view truncated output**: for `machine_exec`, pass `machine` and `cursor` without `command` to page retained output.
