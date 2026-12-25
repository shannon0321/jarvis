Answer an assigned Agent question. Match option labels exactly, or send text for a question without options. Only Main answers a permission request (1: Allow, Always allow or Deny). Other approvals, plans and terminal dialogs are the Owner's. Use ask_escalate for Owner decisions. Give reason to record your decision.

```json
{
  "type": "object",
  "required": ["session_id", "interaction_id", "answers"],
  "properties": {
    "session_id": {
      "type": "string",
      "description": "the agent's session id, or at least its first 8 characters"
    },
    "interaction_id": {
      "type": "string",
      "description": "the waiting interaction's id, from agents_list"
    },
    "answers": {
      "type": "object",
      "description": "Key by exact question (wins), 1-based number (1 or #1), or unique header. Value: text for a question without options, an option label, or labels for multi-select.",
      "additionalProperties": {
        "oneOf": [
          { "type": "string" },
          { "type": "array", "items": { "type": "string" } }
        ]
      }
    },
    "reason": {
      "type": "string",
      "description": "optional: in a sentence, why this answer (kept with the task's decision when a supervision message handed you the card)"
    }
  }
}
```
