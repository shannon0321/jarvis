Wake Main with blocked/question on one to-do. Use progress for notes only (progress logs silently without waking Main). Hard rule: text is at most 300 characters of points; long proof goes in criterion evidence or your session. Ask Main about worker cards via ask_escalate. Wait for the reply before acting.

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
