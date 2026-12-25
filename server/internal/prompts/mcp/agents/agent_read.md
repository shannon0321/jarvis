Read an Agent or conversation. brief returns final_reply. Echo reply_version for changes. Reuse next_seq as since_seq with history; omit after a reset.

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
    "mode": {
      "type": "string",
      "description": "final_reply shows only the latest assistant reply and read metadata.",
      "enum": ["default", "final_reply"]
    },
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
