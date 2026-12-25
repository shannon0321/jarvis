Update an existing page atomically. Each edit replaces unique old text with new, sets a section to text (empty removes it), or appends text under a heading, new or not. Replace what stopped being true instead of adding to it. Refresh the ref after a conflict. Never store credentials or task logs. If the outcome is unclear, read the page before retrying.

```json
{
  "type": "object",
  "properties": {
    "ref": {
      "type": "string",
      "description": "Versioned ref from read."
    },
    "edits": {
      "type": "array",
      "items": {
        "type": "object",
        "properties": {
          "old": {
            "type": "string"
          },
          "new": {
            "type": "string"
          },
          "section": {
            "type": "string"
          },
          "append": {
            "type": "string"
          },
          "text": {
            "type": "string"
          }
        },
        "additionalProperties": false
      }
    },
    "summary": {
      "type": "string",
      "description": "New summary in Chinese and English. Search shows it, so correct it when an edit makes it wrong."
    },
    "verify": {
      "type": "array",
      "items": {
        "type": "string"
      },
      "description": "Questions that must find the page. They are saved with it."
    },
    "topics": {
      "type": "array",
      "items": {
        "type": "string"
      },
      "description": "Additional search terms."
    }
  },
  "required": [
    "ref"
  ],
  "additionalProperties": false
}
```
