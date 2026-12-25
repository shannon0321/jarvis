Send text or assign a task. Check delivery before waiting: accepted is queued, visible is in the conversation; held, expired or unconfirmed need attention. interrupt clears queued input and stops the turn. Only new text follows. Empty text with model or effort updates idle settings. Persona conversations take text only.

Details: .claude/skills/persona-work/references/agent-send.md.

```json
{
  "type": "object",
  "required": ["session_id"],
  "properties": {
    "session_id": {
      "type": "string",
      "description": "an Agent's session id or a conversation's id"
    },
    "text": {
      "type": "string"
    },
    "interrupt": {
      "type": "boolean",
      "description": "an Agent only: stop its current turn"
    },
    "model": {
      "type": "string",
      "description": "owner-approved"
    },
    "effort": {
      "type": "string",
      "description": "effort"
    },
    "attachments": {
      "type": "array",
      "maxItems": 8,
      "items": { "type": "integer" },
      "description": "owner's files this turn by number from 1"
    },
    "handoff": {
      "type": "object",
      "required": ["todo_id", "receiving_todo_id", "head", "check", "until"],
      "additionalProperties": false,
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
      "properties": {
        "check_in": {"type": "string", "description": "when to check the new assignment, default 20m"},
        "title": {
          "type": "string",
          "description": "Short label in the owner's language. Display may shorten it."
        },
        "done_when": {
          "type": "array",
          "maxItems": 6,
          "items": { "type": "string" },
          "description": "Up to 6 checkable results. Put details in text."
        },
        "todo_id": {
          "type": "string",
          "description": "existing to-do"
        },
        "replace_leader": {
          "type": "string",
          "description": "with todo_id: idle leader or sole executor, [machine/]session_id (8+ chars)"
        },
        "part_of": {
          "type": "string", "description": "Related task ID. Defaults to this Agent’s last task. Empty means standalone."
        },
        "supervisor": {
          "type": "boolean",
          "description": "true: Supervisor Agent, else Main. With todo_id omit or match current mode."
        }
      }
    }
  }
}
```
