Hand out tracked work: one focused piece per worker, with facts and a checkable done_when. Put a goal's pieces under part_of from batch 1, a new wave under group. From 3 open pieces they share a Supervisor Agent that checks, reworks and closes them; you accept the goal. Model overrides need owner approval.

```json
{
  "type": "object",
  "additionalProperties": false,
  "required": ["tasks"],
  "properties": {
    "part_of": {"type": "string", "description": "Parent or prior todo_ ID, or goal title. Omit for standalone."},
    "group": {"type": "string", "maxLength": 256, "pattern": "\\S", "description": "Create or reuse a topic under an open root ID or, for Main, a goal title in part_of."},
    "supervisor": {"type": "boolean", "description": "Who checks these pieces: true, one Supervisor Agent for the goal or group (default from 3 open); false, you."},
    "room_id": {"type": "string", "description": "From Main: the shared chat (room_…) it is for."},
    "room_task_id": {"type":"string","pattern":"^line_[0-9a-f]{24}$","description":"Bind each public_title as a step."},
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
          "public_title": {"type": "string", "maxLength": 80, "description": "For a shared chat: what the others there read."},
          "prompt": {"type": "string", "pattern": "\\S", "description": "Goal, limits and facts. Rules are added."},
          "machine": {"type": "string", "pattern": "\\S", "description": "machines_list ID."},
          "repo": {"type": "string"},
          "cwd": {"type": "string", "description": "Working directory. Required for new Agents."},
          "create_dir": {"type": "boolean", "description": "Mkdir cwd (1 lvl)."},
          "done_when": {
            "type": "array",
            "minItems": 1,
            "maxItems": 6,
            "items": {"type": "string", "pattern": "\\S"},
            "description": "Checkable results. Ongoing work lasts until the owner ends it."
          },
          "tier": {"type": "string", "description": "machines_list tier."},
          "model": {
            "type": "string", "maxLength": 256, "pattern": "^\\s*(~?[A-Za-z0-9][A-Za-z0-9._/:@\\[\\]-]*)?\\s*$"
          },
          "effort": {"type": "string"},
          "context_policy": {
            "type": "object", "additionalProperties": false,
            "description": "Owner-approved token counts. Omit either to inherit. See tool_info for context-policy.",
            "properties": {
              "context_window_tokens": {"type": "integer", "minimum": 1, "description": "Requested total window."},
              "auto_compact_tokens": {"type": "integer", "minimum": 1, "description": "Trigger for automatic compaction of active context, within the usable window."}
            }
          },
          "todo_id": {
            "type": "string", "pattern": "^\\s*(todo_\\S+)?\\s*$",
            "description": "Go on with this to-do, open or finished. With agent, that Agent joins it, or takes over if its own rests."
          },
          "agent": {
            "type": "string", "maxLength": 256,
            "description": "Omit for a new Agent. Reuse by session_id or single-worker todo_id."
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
            "description": "Only if it can do nothing before these finish."
          },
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
