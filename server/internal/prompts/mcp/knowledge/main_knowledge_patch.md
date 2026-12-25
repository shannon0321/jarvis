Update a page atomically. Edits replace unique old text, set a section (empty removes it) or append under a heading; replace what stopped being true. Use dispute alone to flag a wrong claim. Reread on conflict; no credentials or task logs. Rules: rule, applies_to (global|repo:<id>), quote (words or odc_ id).

```json
{
  "type": "object",
  "properties": {
    "ref": {"type": "string", "description": "Versioned ref from read."},
    "edits": {
      "type": "array",
      "items": {
        "type": "object",
        "properties": {"old": {"type": "string"}, "new": {"type": "string"}, "section": {"type": "string"}, "append": {"type": "string"}, "text": {"type": "string"}},
        "additionalProperties": false
      }
    },
    "summary": {"type": "string", "description": "Chinese and English; fix it when an edit makes it wrong."},
    "verify": {"type": "array", "items": {"type": "string"}, "description": "Questions that must find the page."},
    "topics": {"type": "array", "items": {"type": "string"}},
    "rule": {"type": "string"}, "applies_to": {"type": "string"}, "quote": {"type": "string"}, "until": {"type": "string"}, "replaces": {"type": "string"}, "dispute": {"type": "string"}
  },
  "required": ["ref"],
  "additionalProperties": false
}
```
