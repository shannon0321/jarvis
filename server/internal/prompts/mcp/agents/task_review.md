Record one review verdict (accept, rework, wait, or close) or fingerprint-pinned verification probes on a supervised to-do, judging against current done_when criteria from todo_get. A Supervisor Agent's accept closes ordinary subtasks while root goals and effect tasks route to Main; never accept an ongoing role per round (use wait or agent_send). Rework can reopen an accepted task with its original Agent. Close unsupervised items with todo_update instead, and call tool_info("task_review") for verification, rework rounds, and waits.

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
      "description": "Records gaps before sending them back. After 10 rounds the next request asks above. Approval grants 10 more rounds on this task.",
      "properties": {
        "gaps": {"type": "array", "minItems": 1, "maxItems": 6, "items": {"type": "string"}},
        "criteria": {"type": "array", "maxItems": 6, "items": {"type": "integer", "minimum": 1}, "description": "Current done_when numbers the gaps concern. Name them so repeated gaps on a criterion are recognized."},
        "approve_question": {"type": "string", "maxLength": 200, "description": "For the conversation above. Use the exact open question key to approve 10 more rounds and send these gaps."},
        "member": {"type": "string", "description": "Worker session ID when several Agents work on the task."}
      }
    },
    "wait": {
      "type": "object",
      "required": ["in"],
      "description": "in: next check (30m, 3d); summary for the owner; label, actor, link: outside blocker; after: todo_ IDs. Refused on an open question, except Main's after.",
      "properties": {
        "in": {"type": "string"},
        "summary": {"type": "string"},
        "label": {"type": "string"},
        "actor": {"type": "string"},
        "link": {"type": "string"},
        "after": {"type": "array", "items": {"type": "string"}}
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
