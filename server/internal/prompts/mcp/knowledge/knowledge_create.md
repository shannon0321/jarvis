Create a verified page after checking for an existing one. Use patch for corrections. Supply real evidence and bilingual recall questions. Never store credentials or task logs. If the outcome is unclear, read the page before retrying.

```json
{
  "type": "object",
  "properties": {
    "markdown": {
      "type": "string",
      "description": "Start with # Title, a bilingual summary paragraph and the body. Include ## Evidence followed by YYYY-MM-DD, source kind (doc, code, test, command, live_test or user_confirmed) and supporting facts."
    },
    "questions": {
      "type": "array",
      "items": {
        "type": "string"
      },
      "minItems": 2,
      "description": "One Chinese and one English-only question at minimum, in the page's words."
    },
    "kind": {
      "type": "string",
      "default": "qa",
      "enum": [
        "person",
        "team",
        "project",
        "service",
        "repo",
        "infra",
        "tool",
        "runbook",
        "incident",
        "decision",
        "qa"
      ]
    },
    "domain": {
      "type": "string",
      "description": "Required unless only one domain is registered."
    }
  },
  "required": [
    "markdown",
    "questions"
  ],
  "additionalProperties": false
}
```
