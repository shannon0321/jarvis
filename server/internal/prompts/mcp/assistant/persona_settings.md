Use list(prefix="<domain>.") → describe(key) → get/set(key). Only list takes max_bytes, view or cursor. Names use `assistant.name` or `assistant.owner_name`. Writes return a revert token. Keep secrets on native cards and out of chat. Respect owner scope and authorization quotes. See tool_info("persona_settings") for context_policy, model uses and rollback.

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
    "dry_run": {"type": "boolean", "description": "Only where describe offers a dry run."}
  },
  "additionalProperties": false
}
```
