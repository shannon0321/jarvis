List keys or domains by prefix. Describe first. Writes return a revert token. Test without saving. Use native cards for secrets. Keep secrets out of chat. Respect owner scope and authorization quotes. context_policy replaces overrides for new starts. Set context_window_tokens (capacity) or auto_compact_tokens (trigger) as positive integers. Omit the object to keep current overrides. Send {} to inherit both. Check sources and native confirmation.

```json
{
  "type": "object",
  "properties": {
    "max_bytes":{"type":"integer","minimum":4,"maximum":65536},"view":{"type":"string","enum":["head","tail"]},"cursor":{"type":"string","description":"next_cursor with same view and target"},"prefix":{"type":"string","description":"keys under this prefix"},
    "action": {"type": "string", "enum": ["list", "describe", "get", "set", "test", "add", "remove", "import", "export", "revert"], "description": "default list"},
    "key": {"type": "string"},
    "value": {
      "type": ["string", "number", "integer", "boolean", "object", "array", "null"],
      "description": "set: the new value; add: the item; test: the provider ID; revert: the revert_token"
    },
    "id": {"type": "string", "description": "remove: which item (from get)"},
    "dry_run": {"type": "boolean", "description": "check a change without saving it"}
  },
  "additionalProperties": false
}
```
