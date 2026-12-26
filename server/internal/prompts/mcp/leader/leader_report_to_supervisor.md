Wake Main with blocked/question on one to-do (progress logs silently without waking Main). Hard rule: text is at most 300 characters of points; long proof goes in criterion evidence or your session. Forward worker cards with ask_escalate. After blocked/question, leave that to-do for the reply; no task_review wait.

```json
{
  "type": "object",
  "required": ["kind", "text"],
  "additionalProperties": false,
  "properties": {
    "kind": {"type": "string", "enum": ["blocked", "question", "progress"]},
    "todo_id": {"type": "string", "description": "The to-do it is about."},
    "text": {"type": "string", "description": "What happened, what Main should decide or do"},
    "evidence": {"type": "array", "maxItems": 8, "items": {"type": "string"}, "description": "Up to 8 proofs."}
  }
}
```
