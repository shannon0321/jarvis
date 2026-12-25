Persona's own settings, changed in conversation. `list` gives the domains, `list` with `prefix` (e.g. `models.`) their keys; `describe` a key before changing it: value schema, risk, when it applies, checks and rollback. `get` reads one. `set`, `add` and `remove` apply at once and answer with a receipt (before, after, applies, revert_token); `dry_run: true` checks a change without saving it; `revert` with a revert_token undoes one. Risk `self` (this chat's own model, launcher or computer) is probed first and rolls back by itself if the next turn fails. Connections, launcher gateways and keys, and secret inputs use the owner's native card: stop while it is pending, and never ask for or send a secret in chat. Change only what the owner asked; never invent a quote or widen a standing authorization. `launchers` and `connections.a2a` are keys too: describe them first.

Details: .claude/skills/persona-work/references/persona-settings.md in the working dir.

```json
{
  "type": "object",
  "properties": {
    "max_bytes":{"type":"integer","minimum":4,"maximum":65536},"view":{"type":"string","enum":["head","tail"]},"cursor":{"type":"string","description":"next_cursor with same view and target"},"prefix":{"type":"string","description":"keys under this prefix"},
    "action": {"type": "string", "enum": ["list", "describe", "get", "set", "test", "add", "remove", "sync", "restore", "import", "revert"], "description": "default list"},
    "key": {"type": "string"},
    "value": {
      "type": ["string", "number", "integer", "boolean", "object", "array", "null"],
      "description": "set: the new value; add: the item; test: what describe says; revert: the revert_token"
    },
    "id": {"type": "string", "description": "remove: which item (from get)"},
    "dry_run": {"type": "boolean", "description": "check a set, add or remove without saving it"}
  },
  "additionalProperties": false
}
```
