Update a page atomically: replace what stopped being true. Reread on conflict; no credentials or task logs.

```json
{
  "type": "object",
  "properties": {
    "ref": {"type": "string", "description": "Versioned ref from read."},
    "edits": {
      "type": "array",
      "description": "Each: old+new (unique old), section+text (empty removes) or section+append.",
      "items": {
        "type": "object",
        "properties": {"old": {"type": "string"}, "new": {"type": "string"}, "section": {"type": "string"}, "append": {"type": "string"}, "text": {"type": "string"}},
        "additionalProperties": false
      }
    },
    "summary": {"type": "string", "description": "Chinese and English; fix it when an edit makes it wrong."},
    "verify": {"type": "array", "items": {"type": "string"}, "description": "Questions that must find the page."},
    "topics": {"type": "array", "items": {"type": "string"}, "description": "Extra search terms."},
    "rule": {"type": "string", "description": "Owner's full rule, including conditions and exceptions, with applies_to (global, repo:ID, or dispatch for only Main and supervisors), quote (their words or odc_ id); until: YYYY-MM-DD or none; replaces: a rule it ends, same:PAGE or none."},
    "applies_to": {"type": "string"}, "quote": {"type": "string"}, "until": {"type": "string"}, "replaces": {"type": "string"},
    "dispute": {"type": "string", "description": "Flag a wrong claim, alone."}
  },
  "required": ["ref"],
  "additionalProperties": false
}
```
