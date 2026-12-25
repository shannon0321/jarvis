Plan and dispatch tasks in the owner's language. See .claude/skills/persona-work/references/task-plan.md.

```json
{
  "type": "object",
  "additionalProperties": false,
  "required": ["tasks"],
  "properties": {
    "part_of": {"type": "string", "description": "Open parent's todo_ ID, even for one task; if none, a title for several. Follow-up: related task's ID."},
    "tasks": {
      "type": "array",
      "minItems": 1,
      "maxItems": 8,
      "description": "1–8 tasks, numbered from #1.",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["title", "prompt", "machine", "done_when"],
        "properties": {
          "title": {"type": "string", "minLength": 1, "maxLength": 4096, "pattern": "\\S", "description": "Short label."},
          "prompt": {"type": "string", "pattern": "\\S", "description": "Nonblank assignment."},
          "machine": {"type": "string", "pattern": "\\S", "description": "machines_list ID; check machine_policy."},
          "machine_policy": {"type": "string", "enum": ["fixed", "flexible"], "description": "fixed (default) or flexible (reroute if unhealthy)."},
          "cwd": {"type": "string", "description": "Outside Assistant workspace; omit for inferred containers."},
          "supervisor": {
            "type": "boolean",
            "description": "true: Supervisor Agent, else Main."
          },
          "done_when": {
            "type": "array",
            "minItems": 1,
            "maxItems": 6,
            "items": {"type": "string"},
            "description": "1–6 checkable results, at least one nonblank. Put details in prompt."
          },
          "tier": {"type": "string", "description": "machines_list preset."},
          "model": {
            "type": "string", "maxLength": 256, "pattern": "^\\s*(~?[A-Za-z0-9][A-Za-z0-9._/:@\\[\\]-]*)?\\s*$",
            "description": "Owner override."
          },
          "effort": {"type": "string", "description": "Owner override."},
          "todo_id": {
            "type": "string", "pattern": "^\\s*(todo_\\S+)?\\s*$",
            "description": "Unique reusable todo_ ID from this chat or hand-off."
          },
          "related_to": {
            "type": "array",
            "items": {"type": "string", "pattern": "^\\s*(todo_\\S+|#[1-8])\\s*$"},
            "maxItems": 32,
            "description": "Main only: up to 32 todo_ IDs or #1–#8 slots. No self."
          },
          "supersedes": {
            "type": "string", "pattern": "^\\s*(todo_\\S+)?\\s*$",
            "description": "Open to-do of yours this task replaces: closed as superseded when it starts."
          },
          "after": {
            "type": "array",
            "items": {"type": "string", "pattern": "^\\s*(todo_\\S+|#[1-8])\\s*$"},
            "description": "Wait for todo_ IDs or #1–#8 slots to succeed. A parent counts when all subtasks are done."
          },
          "phase": {"type": "string", "enum": ["verify", "effect"], "description": "verify: test and report, no effects unless standing-authorized. effect: its effects after an accepted verify task."},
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
            "type": "string", "enum": ["wake"],
            "description": "wake or omit."
          },
          "attachments": {
            "type": "array",
            "maxItems": 8,
            "items": {"type": "integer", "minimum": 1},
            "description": "Up to 8 owner files, numbered from 1 this turn."
          },
          "workers": {
            "type": "array", "minItems": 2, "maxItems": 8,
            "description": "One to-do, one supervisor, 2–8 Agents; #1 runs as this task.",
            "items": {
              "type": "object", "additionalProperties": false, "required": ["title", "prompt"],
              "properties": {
                "title": {"type": "string", "maxLength": 60, "description": "Role."},
                "prompt": {"type": "string", "description": "Its part."},
                "machine": {"type": "string"}, "cwd": {"type": "string"}, "tier": {"type": "string"},
                "done_when": {"type": "array", "items": {"type": "string"}, "description": "Its criteria: numbers or text."}
              }
            }
          }
        }
      }
    }
  }
}
```
