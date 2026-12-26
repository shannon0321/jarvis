Update a page atomically. Edits replace unique old text (old+new), set a section (section+text, empty removes it) or append under a heading (section+append). Replace what stopped being true. Use dispute alone to flag a wrong claim without editing. Refresh ref on conflict; never store credentials or task logs.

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
    },
    "dispute": {
      "type": "string",
      "description": "Flag a wrong claim without editing."
    }
  },
  "required": [
    "ref"
  ],
  "additionalProperties": false
}
```
