Dispatch tasks in the owner's language. See .claude/skills/persona-work/references/task-plan.md.

```json
{
  "type": "object",
  "additionalProperties": false,
  "required": ["tasks"],
  "properties": {
    "part_of": {"type": "string", "description": "Open parent todo_ ID even for one task, or a title for several. Follow-up: related task ID."},
    "group": {"type": "string", "maxLength": 256, "pattern": "\\S", "description": "Create or reuse this topic under an open root part_of."},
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
          "prompt": {"type": "string", "pattern": "\\S", "description": "Assignment."},
          "machine": {"type": "string", "pattern": "\\S", "description": "machines_list ID."},
          "machine_policy": {"type": "string", "enum": ["fixed", "flexible"], "description": "Default: fixed."},
          "repo": {"type": "string"},
          "cwd": {"type": "string", "description": "Outside Assistant workspace; omit for inferred containers."},
          "create_dir": {"type": "boolean", "description": "Create cwd (1 level)."},
          "supervisor": {
            "type": "boolean",
            "description": "Use a Supervisor Agent."
          },
          "done_when": {
            "type": "array",
            "minItems": 1,
            "maxItems": 6,
            "items": {"type": "string"},
            "description": "Checkable results; details in prompt."
          },
          "tier": {"type": "string", "description": "machines_list preset."},
          "model": {
            "type": "string", "maxLength": 256, "pattern": "^\\s*(~?[A-Za-z0-9][A-Za-z0-9._/:@\\[\\]-]*)?\\s*$",
            "description": "Owner override."
          },
          "effort": {"type": "string", "description": "Owner override."},
          "todo_id": {
            "type": "string", "pattern": "^\\s*(todo_\\S+)?\\s*$",
            "description": "Reusable todo_ ID."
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
          "phase": {"type": "string", "enum": ["verify", "effect"], "description": "verify: test and report; effects need standing approval. effect: after accepted verification."},
          "effects": {"type": "array", "items": {"type": "string", "enum": ["merge", "push", "deploy-test", "deploy-production", "send", "delete", "spend"]}, "description": "Irreversible actions it may take."},
          "resources": {
            "type": "array",
            "maxItems": 8,
            "description": "≤8 leases: unique nonblank keys, ≤512 UTF-8 bytes; shared/exclusive.",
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
            "type": "string", "enum": ["wake"]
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
