Main creates and closes root goals and asks the owner via decision_request. Supervisors plan, verify and close subtasks, escalating one hop via report_to_supervisor. Each worker gets one focused piece with goal decisions, standing rules, the L1 catalog and done_when. Group parallel or staged work under part_of from batch 1. Use supervisor for 3+ or ongoing tasks. Model overrides need owner approval.

```json
{
  "type": "object",
  "additionalProperties": false,
  "required": ["tasks"],
  "properties": {
    "part_of": {"type": "string", "description": "Parent or prior todo_ ID, or goal title. Omit for standalone."},
    "group": {"type": "string", "maxLength": 256, "pattern": "\\S", "description": "Create or reuse a topic even for one task. Requires an open root ID in part_of or, for Main, a goal title."},
    "room_id": {"type": "string", "description": "From Main: the shared chat (room_…) it is for."},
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
          "cwd": {"type": "string", "description": "Required for new Agents. Give the working directory explicitly."},
          "create_dir": {"type": "boolean", "description": "Mkdir cwd (1 lvl)."},
          "supervisor": {"type": "boolean"},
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
            "description": "Who does it: a to-do ID (its Agent), a session ID, or `new: <why>`. Omit for a new one; if a free Agent knows the subject, you choose first."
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
          "phase": {"type": "string", "enum": ["verify"], "description": "Independent verification. The author cannot review their work."},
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
