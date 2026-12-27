Dispatch workers to subtasks in your supervised request and return their to-do IDs. Omit part_of to use your supervised root, or give an open todo_ ID in your tree. With the top-level root as part_of, group creates or reuses a topic within it.

```json
{
  "type": "object",
  "additionalProperties": false,
  "required": ["tasks"],
  "properties": {
    "part_of": {"type": "string", "description": "Open parent todo_ ID in your tree."},
    "group": {"type": "string", "maxLength": 256, "pattern": "\\S", "description": "Topic under your top-level root."},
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
          "cwd": {"type": "string", "description": "Working directory. Omit for inferred containers."},
          "create_dir": {"type": "boolean", "description": "Create one directory level."},
          "repo": {"type": "string"},
          "role": {"type": "string", "description": "Omit for a standard worker, or name an eligible worker role from tool_policy."},
          "tier": {"type": "string", "description": "Preset from machines_list."},
          "model": {"type": "string", "description": "Owner override."},
          "effort": {"type": "string", "description": "Owner override."},
          "context_policy": {
            "type": "object", "additionalProperties": false,
            "description": "Owner override in tokens. Omit fields to inherit.",
            "properties": {
              "context_window_tokens": {"type": "integer", "minimum": 1},
              "auto_compact_tokens": {"type": "integer", "minimum": 1}
            }
          },
          "done_when": {"type": "array", "minItems": 1, "maxItems": 6, "items": {"type": "string"}, "description": "Checkable results."},
          "todo_id": {"type": "string", "description": "Reusable open todo_ ID in your tree."},
          "after": {"type": "array", "items": {"type": "string"}, "description": "Prerequisite todo_ IDs in your tree or slots #1–#8 in this plan."},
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
