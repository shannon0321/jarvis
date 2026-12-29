Record one review verdict (accept, rework, wait, or close) or fingerprint-pinned verification probes on a supervised to-do, judging against current done_when criteria from todo_get. Supervisors close pieces. Main accepts goals and owner-reserved pieces. Never accept an ongoing role per round (use wait or agent_send). Rework also reopens an accepted task. Close unsupervised items with todo_update instead, and call tool_info("task_review") for verification, rework rounds, and waits.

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
      "description": "evidence: proof (output, SHA) per criterion; also_done: extras; {} confirms a supervisor's accept.",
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
      "description": "gaps for the Agent; criteria: the done_when numbers they concern; approve_question: the open question's key, for 10 more rounds; member: session ID if several.",
      "properties": {
        "gaps": {"type": "array", "minItems": 1, "maxItems": 6, "items": {"type": "string"}},
        "criteria": {"type": "array", "maxItems": 6, "items": {"type": "integer", "minimum": 1}},
        "approve_question": {"type": "string", "maxLength": 200},
        "member": {"type": "string"}
      }
    },
    "wait": {
      "type": "object",
      "required": ["in"],
      "description": "in: next check (30m, 3d); summary for the owner; label, actor, link: outside blocker. Wake early on after (todo_ IDs) or room_id (Main only, next peer message). Open questions require Main's after.",
      "properties": {
        "in": {"type": "string"},
        "summary": {"type": "string"},
        "label": {"type": "string"},
        "actor": {"type": "string"},
        "link": {"type": "string"},
        "after": {"type": "array", "items": {"type": "string"}},
        "room_id": {"type": "string"}
      }
    },
    "close": {
      "type": "object",
      "required": ["outcome", "why"],
      "description": "Main only; why: a sentence, owner's language.",
      "properties": {
        "outcome": {"type": "string", "enum": ["cannot", "unwanted"]},
        "why": {"type": "string"}
      }
    },
    "verification": {
      "type": "array",
      "maxItems": 6,
      "description": "New probes need policy, result and proof. Only with accept, reuse a cached pass by criterion or criterion_id and exact subject_fingerprint alone.",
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
