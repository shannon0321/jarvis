Start a peer and get its address. Main wakes after a standalone peer's first turn. Use task_plan for supervision and a2a_send for warm peers. Prefer a tier and an approved launcher. Defaults follow yours. Remote peers need cwd and an approved launcher.

```json
{
  "type": "object",
  "additionalProperties": false,
  "required": ["prompt"],
  "properties": {
    "prompt": {"type": "string", "maxLength": 12000, "description": "Full assignment."},
    "title": {"type": "string", "maxLength": 60},
    "machine_id": {"type": "string"},
    "cwd": {"type": "string", "description": "Absolute path there."},
    "create_dir": {"type": "boolean", "description": "Create one cwd level."},
    "repo": {"type": "string", "description": "Repository if cwd is outside it."},
    "launcher": {"type": "string", "description": "Default yours or the tier's."},
    "tier": {"type": "string", "description": "Listed preset."},
    "model": {"type": "string", "description": "Exact listed ID, including vendor/ or [1m]."},
    "effort": {"type": "string", "description": "Listed effort."},
    "context_policy": {
      "type": "object", "additionalProperties": false,
      "description": "Owner-approved token counts. Omit to inherit.",
      "properties": {
        "context_window_tokens": {"type": "integer", "minimum": 1},
        "auto_compact_tokens": {"type": "integer", "minimum": 1}
      }
    },
    "scope": {"type": "string", "maxLength": 1000},
    "deliverable": {"type": "string", "maxLength": 1000},
    "max_turns": {"type": "integer", "minimum": 1, "description": "Input count including the first."},
    "fanout_limit": {"type": "integer", "minimum": 5, "maximum": 16, "description": "Raise the cap of 4 active children."}
  }
}
```
