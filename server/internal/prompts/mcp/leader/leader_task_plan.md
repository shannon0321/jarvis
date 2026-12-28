Dispatch subtasks within your supervised request. Use part_of for an open parent in your tree. It defaults to your root. Returns to-do IDs.

```json
{
  "type": "object",
  "additionalProperties": false,
  "required": ["tasks"],
  "properties": {
    "part_of": {"type": "string", "description": "Open parent todo_ in your tree."},
    "group": {"type": "string", "maxLength": 256, "pattern": "\\S", "description": "Create or reuse a root topic."},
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
          "todo_id": {"type": "string", "description": "Existing todo_ ID in your tree, including an accepted task."},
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
