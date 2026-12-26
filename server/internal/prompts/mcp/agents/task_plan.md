Dispatch tasks in the owner's language. Follow-ups on the same computer and directory go to that Agent (agent_send). A receipt means queued, not started: check the to-do.

```json
{
  "type": "object",
  "additionalProperties": false,
  "required": ["tasks"],
  "properties": {
    "part_of": {"type": "string", "description": "Open parent todo_ ID (even for one task), or a title for several; follow-up: the earlier task."},
    "group": {"type": "string", "maxLength": 256, "pattern": "\\S", "description": "Topic under an open root part_of."},
    "tasks": {
      "type": "array",
      "minItems": 1,
      "maxItems": 8,
      "description": "Slots #1–#8.",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["title", "prompt", "machine", "done_when"],
        "properties": {
          "title": {"type": "string", "minLength": 1, "maxLength": 4096, "pattern": "\\S", "description": "Short label."},
          "prompt": {"type": "string", "pattern": "\\S", "description": "Goal, limits, needed facts."},
          "machine": {"type": "string", "pattern": "\\S", "description": "machines_list ID."},
          "repo": {"type": "string", "description": "Repo, for the owner's rules."},
          "cwd": {"type": "string", "description": "Outside Assistant workspace; omit for inferred containers."},
          "create_dir": {"type": "boolean", "description": "Create cwd (1 level)."},
          "supervisor": {
            "type": "boolean",
            "description": "Supervisor Agent for big requests."
          },
          "done_when": {
            "type": "array",
            "minItems": 1,
            "maxItems": 6,
            "items": {"type": "string"},
            "description": "Checkable results (delivery too), ≤300 characters each; ongoing role: \"until the owner closes it\"."
          },
          "tier": {"type": "string", "description": "machines_list preset."},
          "model": {
            "type": "string", "maxLength": 256, "pattern": "^\\s*(~?[A-Za-z0-9][A-Za-z0-9._/:@\\[\\]-]*)?\\s*$",
            "description": "Owner override."
          },
          "effort": {"type": "string", "description": "Owner override."},
          "todo_id": {
            "type": "string", "pattern": "^\\s*(todo_\\S+)?\\s*$",
            "description": "To-do with no live Agent."
          },
          "related_to": {
            "type": "array",
            "items": {"type": "string", "pattern": "^\\s*(todo_\\S+|#[1-8])\\s*$"},
            "maxItems": 32,
            "description": "Main only; no self."
          },
          "supersedes": {
            "type": "string", "pattern": "^\\s*(todo_\\S+)?\\s*$",
            "description": "Open to-do this task replaces."
          },
          "after": {
            "type": "array",
            "items": {"type": "string", "pattern": "^\\s*(todo_\\S+|#[1-8])\\s*$"},
            "description": "Wait for todo_ IDs or #1–#8 to succeed."
          },
          "phase": {"type": "string", "enum": ["verify", "effect"], "description": "verify only checks; effect (merge, deploy) is a later task after it."},
          "effects": {"type": "array", "items": {"type": "string", "enum": ["merge", "push", "deploy-test", "deploy-production", "send", "delete", "spend"]}, "description": "Irreversible actions the owner asked for."},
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
          "on_done": {
            "type": "string", "enum": ["wake"], "description": "wake you when it ends."
          },
          "attachments": {
            "type": "array",
            "maxItems": 8,
            "items": {"type": "integer", "minimum": 1},
            "description": "Owner file numbers from this turn."
          }
        }
      }
    }
  }
}
```
