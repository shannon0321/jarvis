List domains or keys by prefix. Describe before changing, including `launchers` and `connections.a2a`. Writes apply at once with a revert token. Self changes require a probe and revert if the next turn fails. Wait for native cards for connections, launcher gateways or secrets. Keep secrets out of chat. Change only what the owner asked and preserve authorization quotes and scope. Context settings take positive token counts and report sources and native confirmation. Omit fields to inherit.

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
