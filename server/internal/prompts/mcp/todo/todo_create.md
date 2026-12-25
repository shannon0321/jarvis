Record personal to-dos and main-chat concerns; an open duplicate title returns the existing item. Plan subtasks with task_plan's top-level part_of.

```json
{
  "type": "object",
  "required": [
    "title"
  ],
  "properties": {
    "title": {
      "type": "string",
      "description": "Short title in the user's language."
    },
    "notes": {
      "type": "string",
      "description": "Details."
    },
    "remind": {
      "type": "string",
      "description": "Future reminder (user time zone, RFC3339 or 30m/2h/1d), only when the user asks for one."
    },
    "kind": {
      "type": "string",
      "enum": [
        "todo",
        "concern"
      ],
      "description": "todo (default); concern (main chat only) stays open until reported with todo_update."
    },
    "related_to": {
      "type": "array",
      "items": {"type": "string"},
      "maxItems": 32,
      "description": "Main conversation only. Existing todo_ IDs for mutually related work."
    },
    "project": {
      "type": "string",
      "description": "Reuse the existing work-area label if clear."
    }
  }
}
```
