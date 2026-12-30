Create a verified page after checking none exists (patch corrects one). No credentials or task logs; if unsure, read first. A rule gets its own page.

```json
{
  "type": "object",
  "properties": {
    "markdown": {"type": "string", "description": "# Title, a bilingual summary, the body, ## Evidence: YYYY-MM-DD, kind (doc, code, test, command, live_test or user_confirmed), facts."},
    "questions": {"type": "array", "items": {"type": "string"}, "minItems": 2, "description": "Chinese and English-only, in the page's words."},
    "kind": {"type": "string", "default": "qa", "enum": ["person", "team", "project", "service", "repo", "infra", "tool", "runbook", "incident", "decision", "qa"], "description": "Page type."},
    "domain": {"type": "string", "description": "Needed if several are registered."},
    "rule": {"type": "string", "description": "Owner's full rule, including conditions and exceptions, with applies_to (global, repo:ID, or dispatch for only Main and supervisors), quote (their words or odc_ id); until: YYYY-MM-DD or none; replaces: a rule it ends, same:PAGE or none."},
    "applies_to": {"type": "string"}, "quote": {"type": "string"}, "until": {"type": "string"}, "replaces": {"type": "string"}
  },
  "required": ["markdown", "questions"],
  "additionalProperties": false
}
```
