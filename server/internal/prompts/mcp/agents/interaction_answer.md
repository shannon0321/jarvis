Answer a waiting Agent question. Only Main answers a permission request (Allow, Always allow or Deny); other approvals, plans and terminal dialogs are the Owner's: forward them with ask_escalate.

```json
{
  "type": "object",
  "required": ["session_id", "interaction_id", "answers"],
  "properties": {
    "session_id": {
      "type": "string",
      "description": "Agent session id (8+ prefix)."
    },
    "interaction_id": {
      "type": "string",
      "description": "From agents_list or the supervision message."
    },
    "answers": {
      "type": "object",
      "description": "Key: question number (\"1\"), header, or exact text (wins). Value: exact option label (a list for multi-select), or free text if it has none.",
      "additionalProperties": {
        "oneOf": [
          { "type": "string" },
          { "type": "array", "items": { "type": "string" } }
        ]
      }
    },
    "reason": {
      "type": "string",
      "description": "Why, in a sentence; kept as the task's decision."
    }
  }
}
```
