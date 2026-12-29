Hand out subtasks of your supervised request. part_of: an open parent in your tree, default your root. Returns to-do IDs.

```json
{
  "type": "object",
  "additionalProperties": false,
  "required": ["tasks"],
  "properties": {
    "part_of": {"type": "string", "description": "Open parent todo_ in your tree."},
    "group": {"type": "string", "maxLength": 256, "pattern": "\\S", "description": "Create or reuse a topic only under your supervised top-level root."},
    "tasks": {
      "type": "array", "minItems": 1, "maxItems": 8,
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["title", "prompt", "machine", "done_when"],
        "properties": {
          "title": {"type": "string", "minLength": 1, "maxLength": 4096, "pattern": "\\S"},
          "prompt": {"type": "string", "pattern": "\\S", "description": "Assignment in the owner's language."},
          "machine": {"type": "string", "pattern": "\\S", "description": "ID from machines_list."},
          "cwd": {"type": "string", "description": "Working directory unless inferred."},
          "create_dir": {"type": "boolean", "description": "Create one directory level."},
          "repo": {"type": "string"},
          "role": {"type": "string", "description": "Eligible tool_policy role. Default worker."},
          "tier": {"type": "string", "description": "Preset from machines_list."},
          "model": {"type": "string", "description": "Owner override."},
          "effort": {"type": "string", "description": "Owner override."},
          "context_policy": {
            "type": "object", "additionalProperties": false,
            "description": "Owner overrides in tokens. Omit either to inherit the window or auto-compaction trigger.",
            "properties": {
              "context_window_tokens": {"type": "integer", "minimum": 1},
              "auto_compact_tokens": {"type": "integer", "minimum": 1}
            }
          },
          "done_when": {"type": "array", "minItems": 1, "maxItems": 6, "items": {"type": "string"}, "description": "Checkable results."},
          "todo_id": {"type": "string", "description": "Go on with this to-do in your tree, open or finished. With agent, that Agent joins it, or takes over if its own rests."},
          "agent": {"type": "string", "maxLength": 256, "description": "Who does it: a to-do ID (its Agent), a session ID, or `new: <why>`. Omit for a new one; if a free Agent knows the subject, you choose first."},
          "after": {"type": "array", "items": {"type": "string"}, "description": "Prerequisite todo_ IDs in your tree or #1–#8 here."},
          "resources": {
            "type": "array", "maxItems": 8,
            "items": {
              "type": "object",
              "additionalProperties": false,
              "required": ["key", "mode"],
              "properties": {
                "key": {"type": "string", "minLength": 1, "maxLength": 512, "pattern": "\\S"},
                "mode": {"type": "string", "enum": ["shared", "exclusive"]}
              }
            }
          },
          "on_done": {"type": "string", "enum": ["wake"]}
        }
      }
    }
  }
}
```
