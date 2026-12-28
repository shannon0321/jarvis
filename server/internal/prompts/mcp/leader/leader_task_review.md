Record one review verdict (accept, rework or wait) or fingerprint-pinned verification probes on a supervised to-do, judging against current done_when criteria from todo_get. Your accept closes ordinary subtasks while root goals and effect tasks route to Main; never accept an ongoing role per round (use wait or agent_send). Rework also reopens an accepted task. Close unsupervised items with todo_update instead, and call tool_info("task_review") for verification, rework rounds, and waits.

```json
{
  "type": "object",
  "required": ["todo_id"],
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
      "description": "Probes (alone or with accept): criterion or criterion_id, subject_fingerprint (e.g. SHA), result.",
      "items": {
        "type": "object",
        "required": ["subject_fingerprint"],
          "properties": {
          "criterion": {"type": "integer", "minimum": 1},
          "criterion_id": {"type": "string"},
          "subject_fingerprint": {"type": "string"},
          "policy": {"type": "string", "enum": ["cacheable", "fresh_required"]},
          "result": {"type": "string", "enum": ["pass", "fail"]},
          "ttl": {"type": "integer", "description": "Seconds, default 3600."},
          "proof": {"type": "string"}
        }
      }
    }
  }
}
```
