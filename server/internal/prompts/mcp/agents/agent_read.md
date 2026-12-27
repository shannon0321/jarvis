Read a coding Agent's recent replies and tool activity by session_id, or another Persona assistant conversation by conversation (never both). Pass brief: true for the latest reply and read metadata (add full: true for the whole reply), echo reply_version to detect changes, or reuse next_seq as since_seq with history for incremental reads. Call tool_info("agent_read") for cursor paging and truncation guidance.

```json
{
  "type": "object",
  "properties": {
    "brief": {"type":"boolean"},
    "reply_version": {"type":"string"},
    "session_id": {
      "type": "string",
      "description": "Agent session id (or 8+ prefix)"
    },
    "turns": {
      "type": "integer"
    },
    "full": {
      "type": "boolean"
    },
    "offset": {"type": "integer"},
    "max_chars": {"type": "integer"},
    "include_tool_output": {
      "type": "boolean",
      "description": "Include bounded previews of successful tool outputs."
    },
    "conversation": {
      "type": "string",
      "description": "Persona conversation id (8+ prefix), instead of session_id"
    },
    "since_seq": {
      "type": "integer",
      "minimum": 0
    },
    "history": {
      "type": "string"
    }
  }
}
```
