List settings by prefix. Describe a key before editing it, including `launchers` and `connections.a2a`. A new name for you or the owner is `assistant.name` or `assistant.owner_name`. Writes return a revert token. Self changes probe first and roll back if the next turn fails. Use native owner cards for gateways, connections and secrets. Keep secrets out of chat and preserve the owner's scope and authorization quotes. See tool_info("persona_settings") for context_policy, model uses and rollback.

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
    "id": {"type": "string", "description": "Item ID from get"},
    "dry_run": {"type": "boolean", "description": "Validate without saving"}
  },
  "additionalProperties": false
}
```
