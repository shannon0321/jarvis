---
summary: Using brief, full, turns, offset, max_chars, include_tool_output, reply_version, and since_seq in agent_read.
---

# `agent_read`: cursors, views, and parameters

- `session_id`: Agent session ID (or 8+ char prefix). Mutually exclusive with `conversation`.
- `conversation`: Persona conversation ID (8+ char prefix) from `agents_list(kind: "conversations")`.
- `brief: true`: returns only the latest assistant reply and read metadata (`reply_version`, `next_seq`, `model`, `effort`). Add `full: true` to return that entire reply without truncation.
- `reply_version`: echo the last returned version to check for changes without re-reading unchanged text.
- `since_seq` + `history`: reuse the previous `next_seq` with its `history` token to fetch only new transcript entries. Drop `since_seq` if the session compacted or reset.
- `turns`, `offset`, `max_chars`: bound multi-turn reads when inspecting earlier context.
- `include_tool_output: true`: includes bounded previews of successful tool outputs (off by default to save context).
