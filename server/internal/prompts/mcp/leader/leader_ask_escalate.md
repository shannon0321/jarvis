Ask Main about a worker card with your recommendation. Keep the card and answer it yourself after Main replies. For other questions use report_to_supervisor.

```json
{
  "type": "object",
  "required": ["todo_id", "reason"],
  "properties": {
    "todo_id": {
      "type": "string",
      "description": "The task's todo_ ID."
    },
    "reason": {
      "type": "string",
      "description": "What to decide and why it is theirs, one line in the owner's language (cut at 120)."
    },
    "recommend": {
      "type": "string",
      "description": "Your pick, an option label if any."
    },
    "urgent": {
      "type": "boolean",
      "description": "Urgency for the escalation hook."
    }
  }
}
```
