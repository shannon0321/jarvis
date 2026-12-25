Read a page or section. Use the returned revision-bound ref for edits and continuations.

```json
{
  "type": "object",
  "properties": {
    "ref": {
      "type": "string",
      "description": "Path, entity ID, or versioned ref."
    },
    "section": {
      "type": "string",
      "description": "Exact heading."
    },
    "cursor": {
      "type": "string",
      "description": "Continue this result."
    }
  },
  "required": [
    "ref"
  ],
  "additionalProperties": false
}
```
