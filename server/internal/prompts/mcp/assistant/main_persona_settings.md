Persona's own settings, changed in conversation. `list` gives domains, `list` with `prefix` (e.g. `models.`) their keys; `describe` a key before changing it for value schema, risk, checks, and rollback; `get` reads one. `set`, `add`, and `remove` apply immediately with a receipt (`revert_token` undoes via `revert`); risk `self` probes live and auto-rolls back on failure. Connections, launcher gateways/keys, and secret inputs use native owner cards (never ask for or send secrets in chat); change only what the owner asked, and call tool_info("persona_settings") for `launchers`, `tool_policy`, `hooks`, `connections.a2a`, and standing authorizations.

```json
{
  "type": "object",
  "properties": {
    "max_bytes":{"type":"integer","minimum":4,"maximum":65536},"view":{"type":"string","enum":["head","tail"]},"cursor":{"type":"string","description":"next_cursor with same view and target"},"prefix":{"type":"string","description":"keys under this prefix"},
    "action": {"type": "string", "enum": [ "list", "describe", "get", "set", "test", "add", "remove", "sync", "restore", "import", "export", "revert", "reload", "probe"], "description": "default list"},
    "key": {"type": "string"},
    "value": {
      "type": ["string", "number", "integer", "boolean", "object", "array", "null"],
      "description": "set: the new value; add: the item; test: what describe says; revert: the revert_token"
    },
    "id": {"type": "string", "description": "remove: which item (from get)"},
    "dry_run": {"type": "boolean", "description": "check a change without saving it"}
  },
  "additionalProperties": false
}
```
