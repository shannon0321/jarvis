List domains or keys by prefix. Describe before edits. Writes apply immediately with a revert token. Probe self changes. A failed next turn reverts them. Use native cards for connections, gateways and secrets. Keep secrets out of chat. Respect owner scope and authorization quotes. context_policy replaces overrides for new starts. Set context_window_tokens (capacity) or auto_compact_tokens (trigger) as positive integers. Omit the object to keep current overrides. Send {} to inherit both. Check sources and native confirmation.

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
