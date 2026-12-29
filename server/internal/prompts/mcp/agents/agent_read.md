Read recent replies and tools by session_id (Agent) or conversation (Persona), never both. Use brief=true for the last reply, add full=true for the whole reply. Recheck with the same target and reply_version alone. For incremental reads use next_seq as since_seq with history. See tool_info("agent_read") for paging.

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
