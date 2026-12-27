Stop, follow up or resume. Changing context limits (tokens) requires owner approval and a stopped Agent.

```json
{
  "type": "object",
  "required": ["todo_id"],
  "additionalProperties": false,
  "properties": {
    "todo_id": {
      "type": "string"
    },
    "session_id": {
      "type": "string"
    },
    "text": {"type": "string"},
    "interrupt": {"type": "boolean"},
    "context_policy": {"type": "object", "additionalProperties": false, "properties": {
      "context_window_tokens": {"type": "integer", "minimum": 1},
      "auto_compact_tokens": {"type": "integer", "minimum": 1}
    }},
    "next_check_in": {"type": "string"}
  }
}
```
