Review todo_get criteria. Accept subtasks. Main accepts goals and owner-reserved pieces. Rework reopens. For ongoing roles use wait or agent_send. Use todo_update for unsupervised items.

```json
{
  "type": "object",
  "required": ["todo_id"],
  "dependentSchemas": {
    "verification": {
      "anyOf": [
        {"required": ["accept"]},
        {"type": "object", "properties": {"verification": {"type": "array", "items": {"type": "object", "required": ["policy", "result", "proof"]}}}}
      ]
    }
  },
  "additionalProperties": false,
  "properties": {
    "todo_id": {
      "type": "string",
      "description": "todo_…"
    },
    "accept": {
      "type": "object",
      "description": "evidence: proof (output, SHA) per criterion; also_done: extras.",
      "properties": {
        "evidence": {
          "type": "array",
          "maxItems": 6,
          "items": {
            "type": "object",
            "required": ["criterion", "proof"],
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
      "description": "gaps for the Agent; criteria: the done_when numbers they concern; member: session ID if several.",
      "properties": {
        "gaps": {"type": "array", "minItems": 1, "maxItems": 6, "items": {"type": "string"}},
        "criteria": {"type": "array", "maxItems": 6, "items": {"type": "integer", "minimum": 1}},
        "member": {"type": "string"}
      }
    },
    "wait": {
      "type": "object",
      "required": ["in"],
      "description": "in: next check (30m, 3d); summary for the owner; label, actor, link: outside blocker; after: todo_ IDs. Refused on an open question.",
      "properties": {
        "in": {"type": "string"},
        "summary": {"type": "string"},
        "label": {"type": "string"},
        "actor": {"type": "string"},
        "link": {"type": "string"},
        "after": {"type": "array", "items": {"type": "string"}}
      }
    },
    "verification": {
      "type": "array",
      "maxItems": 6,
      "description": "Probes need policy, result and proof. Only accept can reuse a criterion and exact fingerprint alone.",
      "items": {
        "type": "object",
        "required": ["subject_fingerprint"],
        "oneOf": [{"required": ["criterion"]}, {"required": ["criterion_id"]}],
        "anyOf": [
          {"required": ["policy", "result", "proof"]},
          {"type": "object", "additionalProperties": false, "properties": {
            "criterion": {"type": "integer"}, "criterion_id": {"type": "string"}, "subject_fingerprint": {"type": "string"}
          }}
        ],
        "properties": {
          "criterion": {"type": "integer", "minimum": 1},
          "criterion_id": {"type": "string"},
          "subject_fingerprint": {"type": "string", "minLength": 1},
          "policy": {"type": "string", "enum": ["cacheable", "fresh_required"]},
          "result": {"type": "string", "enum": ["pass", "fail"]},
          "ttl": {"type": "integer", "description": "Seconds, default 3600."},
          "proof": {"type": "string", "pattern": "\\S"}
        }
      }
    }
  }
}
```
