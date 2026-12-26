Start a peer Agent; reuse a warm one with a2a_send. Defaults: your computer, directory, launcher, model, effort (another computer needs cwd). Prefer a tier (a2a_sessions presets: true); unless you are Main, a launcher must be the Agents' or an active tier's. Returns its address.

```json
{
  "type": "object",
  "additionalProperties": false,
  "required": ["prompt"],
  "properties": {
    "prompt": {"type": "string", "maxLength": 12000, "description": "The whole assignment."},
    "title": {"type": "string", "maxLength": 60, "description": "One line."},
    "machine_id": {"type": "string", "description": "Default yours."},
    "cwd": {"type": "string", "description": "Absolute path there."},
    "create_dir": {"type": "boolean", "description": "Create cwd's last folder if missing."},
    "repo": {"type": "string", "description": "Its repository, when cwd is not one."},
    "launcher": {"type": "string", "description": "Default yours or the tier's."},
    "tier": {"type": "string", "description": "A listed preset."},
    "model": {"type": "string", "description": "Exact listed id, with any vendor/ or [1m]; omit for default."},
    "effort": {"type": "string", "description": "A level the model lists, such as high."},
    "scope": {"type": "string", "maxLength": 1000, "description": "Its assigned scope."},
    "deliverable": {"type": "string", "maxLength": 1000, "description": "What it must hand back."},
    "max_turns": {"type": "integer", "minimum": 1, "description": "Inputs, the opening one included."},
    "fanout_limit": {"type": "integer", "minimum": 5, "maximum": 16, "description": "Raise the cap of 4 active children."}
  }
}
```
