Request the pending rework budget decision. Ask the owner with decision_request and todo_id, then answer your direct report.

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
      "description": "What they decide and why it is theirs, one line in their language (cut at 120)."
    },
    "recommend": {
      "type": "string",
      "description": "Your pick, an option label if any."
    },
    "urgent": {
      "type": "boolean",
      "description": "true: they must act now; pushes even in push grading."
    },
    "options": {
      "type": "array",
      "maxItems": 4,
      "items": {"type": "string"},
      "description": "Open question only: 1–4 answers; omitted, recommend is the only one."
    }
  }
}
```
