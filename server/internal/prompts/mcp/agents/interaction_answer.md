Answer a waiting coding Agent's question card using session_id and interaction_id (from agents_list or a supervision message) with exact option labels and a short reason. Only Main answers permission prompts (Allow, Always allow, or Deny); forward owner-only choices, approvals, plans, and terminal dialogs via ask_escalate. Call tool_info("interaction_answer") for answer formats and boundaries.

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
