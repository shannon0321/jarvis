Message an Agent or assign task. Resume with task unless it holds your open one. Queued text follows the turn. Check held, expired or unconfirmed input. Conversations take text alone. Settings require owner approval.

```json
{
  "type": "object",
  "required": ["session_id"],
  "properties": {
    "session_id": {"type": "string"},
    "text": {
      "type": "string",
      "description": "Omit to interrupt or apply settings."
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
      "description": "Token overrides. Omit fields to inherit. Rebind when stopped.",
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
      "description": "Receiver checks stopped todo_id. Give its to-do, full SHA, check (≤200c) and duration.",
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
