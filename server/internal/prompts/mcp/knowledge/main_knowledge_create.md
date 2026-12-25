Create a verified page after checking for an existing one; patch for corrections. No credentials or task logs; if unsure, read first. A rule gets its own page, fields as in patch.

```json
{
  "type": "object",
  "properties": {
    "markdown": {"type": "string", "description": "# Title, a bilingual summary, the body, ## Evidence: YYYY-MM-DD, kind (doc, code, test, command, live_test or user_confirmed), facts."},
    "questions": {"type": "array", "items": {"type": "string"}, "minItems": 2, "description": "At least one Chinese and one English-only."},
    "kind": {"type": "string", "default": "qa", "enum": ["person", "team", "project", "service", "repo", "infra", "tool", "runbook", "incident", "decision", "qa"]},
    "domain": {"type": "string", "description": "Needed if several are registered."},
    "rule": {"type": "string"}, "applies_to": {"type": "string"}, "quote": {"type": "string"}, "until": {"type": "string"}, "replaces": {"type": "string"}
  },
  "required": ["markdown", "questions"],
  "additionalProperties": false
}
```
