Plan in the owner's language. Give scope and done_when. Group stages or parallel tasks under part_of from batch 1. Use supervisor for 3+ or ongoing tasks. Follow up in place with agent_send(task.todo_id). Model overrides need owner approval.

```json
{
  "type": "object",
  "additionalProperties": false,
  "required": ["tasks"],
  "properties": {
    "part_of": {"type": "string", "description": "Parent or prior todo_ ID or title. Omit for standalone."},
    "group": {"type": "string", "maxLength": 256, "pattern": "\\S", "description": "Topic under part_of."},
    "tasks": {
      "type": "array",
      "minItems": 1,
      "maxItems": 8,
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["title", "prompt", "machine", "done_when"],
        "properties": {
          "title": {"type": "string", "minLength": 1, "maxLength": 4096, "pattern": "\\S", "description": "Short label without model or machine."},
          "prompt": {"type": "string", "pattern": "\\S", "description": "Goal, limits and facts. Rules are added."},
          "machine": {"type": "string", "pattern": "\\S", "description": "machines_list ID."},
          "repo": {"type": "string"},
          "cwd": {"type": "string", "description": "Set the working directory explicitly."},
          "create_dir": {"type": "boolean", "description": "Mkdir cwd (1 lvl)."},
          "supervisor": {"type": "boolean"},
          "done_when": {
            "type": "array",
            "minItems": 1,
            "maxItems": 6,
            "items": {"type": "string"},
            "description": "Checkable results (<=300c); ongoing: until owner closes it."
          },
          "tier": {"type": "string", "description": "machines_list tier."},
          "model": {
            "type": "string", "maxLength": 256, "pattern": "^\\s*(~?[A-Za-z0-9][A-Za-z0-9._/:@\\[\\]-]*)?\\s*$"
          },
          "effort": {"type": "string"},
          "context_policy": {
            "type": "object", "additionalProperties": false,
            "description": "Positive token counts for this task. Omit either to inherit from the matching tier, launcher model, launcher, then catalog. The supervisor uses its own tier.",
            "properties": {
              "context_window_tokens": {"type": "integer", "minimum": 1, "description": "Requested total window."},
              "auto_compact_tokens": {"type": "integer", "minimum": 1, "description": "Trigger for automatic compaction of active context, within the usable window."}
            }
          },
          "todo_id": {
            "type": "string", "pattern": "^\\s*(todo_\\S+)?\\s*$",
            "description": "Rerun this to-do (no live Agent)."
          },
          "related_to": {
            "type": "array",
            "items": {"type": "string", "pattern": "^\\s*(todo_\\S+|#[1-8])\\s*$"},
            "maxItems": 32,
            "description": "Main only; no self."
          },
          "supersedes": {
            "type": "string", "pattern": "^\\s*(todo_\\S+)?\\s*$",
            "description": "To-do this replaces and closes."
          },
          "after": {
            "type": "array",
            "items": {"type": "string", "pattern": "^\\s*(todo_\\S+|#[1-8])\\s*$"},
            "description": "Wait on todo_/#1-#8."
          },
          "phase": {"type": "string", "enum": ["verify", "effect"]},
          "effects": {"type": "array", "items": {"type": "string", "enum": ["merge", "push", "deploy-test", "deploy-production", "send", "delete", "spend"]}, "description": "Irreversible actions asked."},
          "resources": {
            "type": "array",
            "maxItems": 8,
            "description": "Leases, e.g. repo:main.",
            "items": {
              "type": "object",
              "required": ["key", "mode"],
              "additionalProperties": false,
              "properties": {
                "key": {"type": "string", "minLength": 1, "maxLength": 512, "pattern": "\\S"},
                "mode": {"type": "string", "enum": ["shared", "exclusive"]}
              }
            }
          },
          "on_done": {"type": "string", "enum": ["wake"]},
          "attachments": {
            "type": "array",
            "maxItems": 8,
            "items": {"type": "integer", "minimum": 1},
            "description": "Turn files (1-based)."
          }
        }
      }
    }
  }
}
```
