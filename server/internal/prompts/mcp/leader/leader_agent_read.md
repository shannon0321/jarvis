Read worker or peer. brief returns final_reply. Echo reply_version or since_seq with history.

```json
{
  "type": "object",
  "required": [
    "todo_id"
  ],
  "additionalProperties": false,
  "properties": {
    "brief": {"type":"boolean"},
    "reply_version": {"type":"string"},
    "todo_id": {
      "type": "string"
    },
    "session_id": {
      "type": "string"
    },
    "turns": {
      "type": "integer",
      "minimum": 1
    },
    "full": {
      "type": "boolean"
    },
    "mode": {
      "type": "string",
      "enum": ["default", "final_reply"]
    },
    "include_tool_output": {
      "type": "boolean"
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
