Interrupt alone stops. Add text for a follow-up. Text alone resumes when allowed.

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
    "text": {
      "type": "string",
      "description": "the message, required unless interrupting without replacement text"
    },
    "interrupt": {
      "type": "boolean",
      "description": "stop the current turn"
    },
    "next_check_in": {"type": "string", "description": "when you want to check on the worker again, such as 30m"},
    "summary": {
      "type": "string",
      "maxLength": 300,
      "description": "Deprecated. Leave unset."
    }
  }
}
```
