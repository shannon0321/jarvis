Message or assign. Resume with task unless this Agent holds your open task. Queued text follows this turn. Check held, expired or unconfirmed input. Chats take text only. Owner approves settings.

```json
{
  "type": "object",
  "required": ["session_id"],
  "properties": {
    "session_id": {"type": "string"},
    "text": {
      "type": "string",
      "description": "Omit for interrupt or settings alone."
    },
    "interrupt": {
      "type": "boolean",
      "description": "Stop and drop queued input."
    },
    "model": {
      "type": "string",
      "description": "Alone, updates an idle Agent."
    },
    "effort": {"type": "string"},
    "context_policy": {
      "type": "object",
      "additionalProperties": false,
      "description": "Total window and auto-compaction trigger in tokens. Omitted fields stay pinned. Change only when stopped.",
      "properties": {
        "context_window_tokens": {"type": "integer", "minimum": 1},
        "auto_compact_tokens": {"type": "integer", "minimum": 1}
      }
    },
    "attachments": {
      "type": "array",
      "maxItems": 8,
      "items": { "type": "integer" },
      "description": "Owner's turn files (1-based)."
    },
    "handoff": {
      "type": "object",
      "required": ["todo_id", "receiving_todo_id", "head", "check", "until"],
      "additionalProperties": false,
      "description": "Check stopped todo_id. Give receiver, full SHA, check (≤200c) and duration.",
      "properties": {
        "todo_id": { "type": "string" },
        "receiving_todo_id": { "type": "string" },
        "head": { "type": "string" },
        "check": { "type": "string" },
        "until": { "type": "string" }
      }
    },
    "task": {
      "type": ["object", "null"],
      "additionalProperties": false,
      "description": "Assignment. done_when joins text.",
      "properties": {
        "check_in": {"type": "string", "description": "First check, default 20m."},
        "title": {
          "type": "string",
          "description": "Short, owner's language."
        },
        "done_when": {
          "type": "array",
          "maxItems": 6,
          "items": { "type": "string" },
          "description": "Checkable results (≤300c)."
        },
        "todo_id": {
          "type": "string",
          "description": "Open to-do."
        },
        "replace_leader": {
          "type": "string",
          "description": "Idle leader or sole executor of todo_id ([machine/]session_id, 8+)."
        },
        "part_of": {
          "type": "string", "description": "Related task; default its last, \"\": none."
        },
        "supervisor": {"type": "boolean"}
      }
    }
  }
}
```
