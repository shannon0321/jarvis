Answer your direct report's card by session_id and interaction_id with exact labels and a short reason. Use Allow or Deny for permissions and plans within your authority. For missing authority a Supervisor asks Main, and Main uses decision_request. The card stays with you. The answer delivers the decision. Use agent_read before further instructions.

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
