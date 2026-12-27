Start a peer Agent (returns its address; Main wakes when a standalone peer's first turn ends). Use task_plan for supervised work, a2a_send for warm peers. Defaults: your computer, cwd and run settings (remote needs cwd). Prefer a tier; Agents need an approved launcher.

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
