Search the Persona knowledge base for decisions, runbooks, repo facts, and standing rules using bilingual terms and stable identifiers. Always call knowledge_read on the matching path before relying on it or creating a new page, and recheck live facts. Call tool_info("knowledge_search") for search and rule hygiene guidance.

```json
{
  "type": "object",
  "properties": {
    "query": {
      "type": "string",
      "description": "Include stable names and relevant terms in both languages."
    },
    "limit": {
      "type": "integer",
      "minimum": 1,
      "maximum": 20,
      "default": 5
    }
  },
  "required": [
    "query"
  ],
  "additionalProperties": false
}
```
