Read a knowledge page or exact section by path, entity ID, or versioned ref, returning the revision-bound ref required by knowledge_patch and cursor pagination. Always read before patching or relying on standing rules, and recheck live facts. Call tool_info("knowledge_read") for patching and pagination guidance.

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
