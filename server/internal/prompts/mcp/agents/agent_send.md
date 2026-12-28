Message an Agent at work for you: steer, answer, interrupt, change settings. task_plan hands out work. To a colleague in a shared chat: room_send. Queued text follows this turn. Check held, expired or unconfirmed input. Chats take text only. Owner approves settings.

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
    "next_check_in": {
      "type": "string",
      "description": "Look at its task then, such as 30m."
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
    }
  }
}
```
