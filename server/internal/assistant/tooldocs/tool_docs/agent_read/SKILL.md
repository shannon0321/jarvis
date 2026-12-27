---
summary: Read an Agent's transcript or a Persona conversation incrementally using brief, reply_version, and since_seq cursors.
shared_topics:
  - conversations
  - read-pagination
---

# `agent_read`

Use `agent_read` to read a coding Agent's recent replies and tool activity (`session_id`), or another Persona assistant conversation (`conversation`).

## When to use

- Checking what a coding Agent actually did, ran, or replied before reviewing (`task_review`) or answering a status question.
- Reading only the newest assistant reply (`brief: true`, optionally `full: true`).
- Polling for new output incrementally (`reply_version` or `since_seq` + `history`).
- Reading another Persona conversation (`conversation: "<id>"`, omit `session_id`).

## When NOT to use

- **Not to search for sessions**: find session/conversation IDs with `agents_list` first.
- **Not for peer-to-peer Agent reads (Workers)**: Workers without `agent_read` use `a2a_read`.
- **Not to combine `session_id` and `conversation`**: pass one or the other.

## Common pitfalls

- **Start with `brief: true`** when checking whether an Agent finished or what it concluded; only pull deeper `turns` or `include_tool_output: true` when you need command logs.
- **Echo `reply_version` or `next_seq` (`since_seq` + `history`)** to avoid re-reading unchanged history; omit `since_seq` after a compaction/reset.
- **Supervisors**: your `agent_read` takes `todo_id` (and `member` if several) rather than arbitrary `session_id`.
- **Long replies with a web link**: send the owner the link instead of repeating the whole reply verbatim.
