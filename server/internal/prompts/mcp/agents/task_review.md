Review with proof per criterion, rework gaps or wait (e.g. 30m); supervisors submit proof, only Main accepts or closes. See .claude/skills/persona-work/references/task-review.md.

```json
{
  "type": "object",
  "required": ["todo_id"],
  "additionalProperties": false,
  "properties": {
    "todo_id": {
      "type": "string"
    },
    "accept": {
      "type": "object",
      "additionalProperties": false,
      "properties": {
        "evidence": {
          "type": "array",
          "maxItems": 6,
          "items": {
            "type": "object",
            "required": ["criterion", "proof"],
            "additionalProperties": false,
            "properties": {
              "criterion": {"type": "integer", "minimum": 1},
              "proof": {"type": "string"}
            }
          }
        },
        "also_done": {"type": "array", "maxItems": 6, "items": {"type": "string"}}
      }
    },
    "rework": {
      "type": "object",
      "required": ["gaps"],
      "additionalProperties": false,
      "properties": {
        "gaps": {"type": "array", "minItems": 1, "maxItems": 6, "items": {"type": "string"}},
        "member": {"type": "string"}
      }
    },
    "wait": {
      "type": "object",
      "required": ["in"],
      "additionalProperties": false,
      "properties": {
        "in": {"type": "string"},
        "summary": {"type": "string"},
        "label": {"type": "string"},
        "actor": {"type": "string"},
        "link": {"type": "string"},
        "watch": {"type": "string"},
        "after": {"type": "array", "items": {"type": "string"}}
      }
    },
    "close": {
      "type": "object",
      "required": ["outcome", "why"],
      "additionalProperties": false,
      "properties": {
        "outcome": {"type": "string", "enum": ["cannot", "unwanted"]},
        "why": {"type": "string", "description": "in the owner's language: one sentence"}
      }
    },
    "verification": {
      "type": "array",
      "maxItems": 6,
      "items": {
        "type": "object",
        "required": ["subject_fingerprint"],
        "additionalProperties": false,
        "properties": {
          "criterion": {"type": "integer", "minimum": 1, "description": "As in accept.evidence."},
          "criterion_id": {"type": "string", "description": "Exact criterion text instead."},
          "subject_fingerprint": {"type": "string"},
          "policy": {"type": "string", "enum": ["cacheable", "fresh_required"]},
          "result": {"type": "string", "enum": ["pass", "fail"]},
          "verified_at": {"type": "string", "description": "Omit: the hub's time."},
          "ttl": {"type": "integer", "description": "seconds; default 3600, at most 604800"},
          "proof": {"type": "string"}
        }
      }
    }
  }
}
```
