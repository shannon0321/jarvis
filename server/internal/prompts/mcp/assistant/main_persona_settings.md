Use list(prefix="<domain>.") → describe(key) → get/set(key). Only list takes paging. Describe `launchers` and `connections.a2a` first. Untainted Main in bypassPermissions applies changes directly. Untrusted input requires approval. Keep secrets on masked cards. Respect owner scope. Use revert_token when returned. See tool_info("persona_settings") for models, context_policy and rollback.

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
    "dry_run": {"type": "boolean", "description": "Only where describe offers a dry run."}
  },
  "additionalProperties": false
}
```
