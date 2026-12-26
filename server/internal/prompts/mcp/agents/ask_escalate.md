Forward a supervised task's pending Agent cards (questions, permissions, plans) up with your recommendation: a supervisor to Main, Main to the Owner (answer what you can with interaction_answer first). Answers return to those Agents. Your own question is not a card: a supervisor uses report_to_supervisor, Main decision_request. Main only: with no card but an open_question in todo_get, this queues that question on the Owner's Needs you list and returns at once; the answer wakes the supervisor and is kept as a decision.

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
    },
    "standing": {
      "type": "object",
      "description": "Main only, per interaction_id: what going ahead does. A standing grant covering all of it answers the card.",
      "additionalProperties": {
        "type": "object",
        "required": ["actions"],
        "properties": {
          "proceed": {
            "type": "string",
            "description": "Exact label of the go-ahead option; omit if none."
          },
          "actions": {
            "type": "array",
            "items": {"type": "string", "enum": ["merge", "push", "deploy-test", "deploy-production", "send", "delete", "spend", "read", "verify", "edit"]},
            "description": "Every effect of going ahead."
          },
          "target": {
            "type": "string",
            "description": "Its PR URL."
          },
          "paths": {
            "type": "array",
            "items": {"type": "string"},
            "description": "Directories it acts in, absolute or session-relative."
          }
        }
      }
    }
  }
}
```
