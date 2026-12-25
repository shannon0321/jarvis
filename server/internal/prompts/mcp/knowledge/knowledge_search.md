Find knowledge by question or identifier. Read the matching path before relying on it. Recheck live facts.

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
