Dispatch coding Agents on tracked deliverables in the owner's language with explicit machine, cwd, and checkable done_when criteria (receipt means queued, not running). Omit part_of for one standalone Agent; set part_of (and optional group for goal → group → task) from batch 1 for 2+ parallel or staged Agents, with supervisor: true for 3+ subtasks or ongoing roles. Use agent_send for same-directory follow-ups or a collaborator sharing one done_when, and prefer task_plan over bare a2a_create for deliverables. Call tool_info("task_plan") for <launcher>/<model> overrides, effects/phase, worktrees, and examples.

```json
{
  "type": "object",
  "additionalProperties": false,
  "required": ["tasks"],
  "properties": {
    "part_of": {"type": "string", "description": "For 2+ tasks of one goal (parent todo_ ID or title); follow-up: prior task."},
    "group": {"type": "string", "maxLength": 256, "pattern": "\\S", "description": "Topic under root part_of."},
    "tasks": {
      "type": "array",
      "minItems": 1,
      "maxItems": 8,
      "description": "Slots #1-#8.",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["title", "prompt", "machine", "done_when"],
        "properties": {
          "title": {"type": "string", "minLength": 1, "maxLength": 4096, "pattern": "\\S", "description": "Short label, no model or machine."},
          "prompt": {"type": "string", "pattern": "\\S", "description": "Goal, limits, facts. Repo/owner rules are added."},
          "machine": {"type": "string", "pattern": "\\S", "description": "machines_list ID."},
          "repo": {"type": "string", "description": "Repo (rules)."},
          "cwd": {"type": "string", "description": "Runs here; no auto-worktree."},
          "create_dir": {"type": "boolean", "description": "Mkdir cwd (1 lvl)."},
          "supervisor": {
            "type": "boolean",
            "description": "true: 3+ subtasks or ongoing."
          },
          "done_when": {
            "type": "array",
            "minItems": 1,
            "maxItems": 6,
            "items": {"type": "string"},
            "description": "Checkable results (<=300c); ongoing: until owner closes it."
          },
          "tier": {"type": "string", "description": "machines_list tier."},
          "model": {
            "type": "string", "maxLength": 256, "pattern": "^\\s*(~?[A-Za-z0-9][A-Za-z0-9._/:@\\[\\]-]*)?\\s*$",
            "description": "Owner override."
          },
          "effort": {"type": "string", "description": "Owner override."},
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
          "phase": {"type": "string", "enum": ["verify", "effect"], "description": "verify checks; effect follows."},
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
          "on_done": {
            "type": "string", "enum": ["wake"], "description": "wake caller on end."
          },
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
