Schedule a clean session rollover for the main conversation at the end of the current turn. Use this when context is aging, cluttered with old tool output or screenshots, or shifting topics, so the next turn starts in a fresh runtime session seeded with a compact structured brief and live task state instead of relying on lossy built-in compaction. Calling this tool does not interrupt your current turn: finish answering the user normally and cutover runs atomically after your reply is persisted. Provide only what is still open: active task status, anything waiting on the user, and verbatim owner decisions recorded nowhere else. Always keep the owner's standing rules you work under. Cooldown defaults to 15 minutes; set force to true only when an immediate rollover is necessary.

```json
{
  "type": "object",
  "properties": {
    "user_decisions_verbatim": {
      "type": "array",
      "items": {
        "type": "string"
      },
      "description": "Key owner decisions or explicit instructions to preserve word for word."
    },
    "active_tasks_summary": {
      "type": "string",
      "description": "Concise summary of active tasks, current state, and immediate next steps."
    },
    "non_negotiable_rules": {
      "type": "array",
      "items": {
        "type": "string"
      },
      "description": "Hard constraints, invariants, or guardrails that must keep holding in the next session."
    },
    "waiting_for_user": {
      "type": "array",
      "items": {
        "type": "string"
      },
      "description": "Open questions, approvals, or blockers currently waiting on the owner."
    },
    "notes": {
      "type": "string",
      "description": "Optional extra context, caveats, or pointers for the next session."
    },
    "reason": {
      "type": "string",
      "description": "Short reason for rolling over the session."
    },
    "force": {
      "type": "boolean",
      "description": "Override the rollover cooldown window when an immediate handover is needed."
    }
  },
  "additionalProperties": false
}
```
