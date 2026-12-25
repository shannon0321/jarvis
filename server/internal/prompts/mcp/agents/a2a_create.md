Start a peer Agent. Reuse a warm session via a2a_send to retain cached context. Defaults to your computer, directory, launcher, model and effort. Give cwd for another computer. Find tiers with a2a_sessions (presets: true). Returns the peer's address and launcher.

```json
{
  "type": "object",
  "additionalProperties": false,
  "required": ["prompt"],
  "properties": {
    "prompt": {"type": "string", "maxLength": 12000},
    "title": {"type": "string", "maxLength": 60},
    "machine_id": {"type": "string"},
    "cwd": {"type": "string"},
    "create_dir": {"type": "boolean", "description": "Create cwd if missing (single-level only when parent exists; excludes worktrees and reserved paths). Default false."},
    "repo": {"type": "string", "description": "The repository it works on, when cwd is not one."},
    "launcher": {"type": "string"},
    "tier": {"type": "string"},
    "model": {"type": "string", "description": "An id exactly as a tier or the launcher names it, with any vendor/ prefix and [1m] (1M context) suffix: a catalog-only launcher refuses other spellings. Omit for its default."},
    "effort": {"type": "string", "description": "A level the model lists, such as high."},
    "scope": {"type": "string", "maxLength": 1000},
    "deliverable": {"type": "string", "maxLength": 1000},
    "max_turns": {"type": "integer", "minimum": 1, "description": "Managed inputs, including the opening prompt."},
    "fanout_limit": {"type": "integer", "minimum": 5, "maximum": 16, "description": "Raise the default of four active children per task for this launch."}
  }
}
```
