Enumerate literal matches or list authored pages. Follow the cursor until absent for a complete inventory.

```json
{
  "type": "object",
  "properties": {
    "match": {
      "type": "string",
      "description": "Literal text or * for all pages."
    },
    "kind": {
      "type": "string",
      "description": "Authored entity type."
    },
    "cursor": {
      "type": "string",
      "description": "Continue the same scan."
    }
  },
  "required": [
    "match"
  ],
  "additionalProperties": false
}
```
