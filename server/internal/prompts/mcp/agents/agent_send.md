Message, steer, interrupt, assign work to, or update model/effort on an existing coding Agent (or relay text-only to a Persona conversation). Pass task to assign new work or join an open supervised to-do sharing one done_when (task.todo_id); plain text to an Agent whose last task is closed reopens it, and interrupt: true without text stops a turn cleanly. Use task_plan for brand-new Agents or separate parallel lanes, and call tool_info("agent_send") for resuming, handoffs, and attachments.

```json
{
  "type": "object",
  "required": ["session_id"],
  "properties": {
    "session_id": {
      "type": "string",
      "description": "Agent session or conversation id."
    },
    "text": {
      "type": "string",
      "description": "The message; empty only to interrupt or set model/effort."
    },
    "interrupt": {
      "type": "boolean",
      "description": "Stop its turn, drop queued input."
    },
    "model": {
      "type": "string",
      "description": "Owner-approved; alone, updates an idle Agent."
    },
    "effort": {
      "type": "string",
      "description": "Owner-approved."
    },
    "attachments": {
      "type": "array",
      "maxItems": 8,
      "items": { "type": "integer" },
      "description": "Owner's files this turn, from 1."
    },
    "handoff": {
      "type": "object",
      "required": ["todo_id", "receiving_todo_id", "head", "check", "until"],
      "additionalProperties": false,
      "description": "Have it check your stopped to-do todo_id; receiving_todo_id is its own, head a full SHA, check ≤200 chars, until e.g. 36h.",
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
      "description": "Assignment (done_when joins text); omit for a reply.",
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
          "description": "Checkable results, ≤300 characters each."
        },
        "todo_id": {
          "type": "string",
          "description": "Open to-do to join."
        },
        "replace_leader": {
          "type": "string",
          "description": "With todo_id: idle leader or sole executor, [machine/]session_id (8+)."
        },
        "part_of": {
          "type": "string", "description": "Related task; default its last, \"\": none."
        },
        "supervisor": {
          "type": "boolean",
          "description": "true: Supervisor Agent for the request, else as is."
        }
      }
    }
  }
}
```
