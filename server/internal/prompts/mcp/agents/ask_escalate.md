Pass a supervised task's pending cards up with your recommendation. A supervisor forwards to Main for review. Main can answer what it can decide and hand the cards only the Owner can decide to them with this tool. Owner answers return to the original Agents. When no card waits but the task's supervisor has an open question (open_question in todo_get), Main's call queues that question in the Owner's Needs you list instead, with options as its answers, and returns at once: don't wait; the answer wakes the supervisor and is kept as the task's decision.

```json
{
  "type": "object",
  "required": ["todo_id", "reason"],
  "properties": {
    "todo_id": {
      "type": "string",
      "description": "the task's todo id (todo_…), from the supervision message"
    },
    "reason": {
      "type": "string",
      "description": "in a sentence, in the user's language: what they are to decide and why it is theirs"
    },
    "recommend": {
      "type": "string",
      "description": "the option you recommend, in a line (an option's label when there is one)"
    },
    "urgent": {
      "type": "boolean",
      "description": "true: the user must do or decide this themselves now, so it pushes even in push grading"
    },
    "options": {
      "type": "array",
      "maxItems": 4,
      "items": {"type": "string"},
      "description": "for an open question without a card: 1 to 4 answers in the user's language; omitted: recommend is the one answer"
    },
    "standing": {
      "type": "object",
      "description": "Main only, by interaction_id: what going ahead on that card does. Persona answers the card itself when the Owner's standing authorization covers all of it, and hands it to the Owner otherwise",
      "additionalProperties": {
        "type": "object",
        "required": ["actions"],
        "properties": {
          "proceed": {
            "type": "string",
            "description": "the exact label of the option that goes ahead; omitted when the question offers none"
          },
          "actions": {
            "type": "array",
            "items": {"type": "string", "enum": ["merge", "push", "deploy-test", "deploy-production", "send", "delete", "spend", "read", "verify", "edit"]},
            "description": "every effect of going ahead"
          },
          "target": {
            "type": "string",
            "description": "the URL of the pull request it acts on"
          },
          "paths": {
            "type": "array",
            "items": {"type": "string"},
            "description": "the directories it acts in, absolute or relative to the session's"
          }
        }
      }
    }
  }
}
```
