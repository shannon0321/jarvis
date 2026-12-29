Use list(prefix="<domain>.") → describe(key) → get/set(key). Only list takes max_bytes, view or cursor. Names use `assistant.name` or `assistant.owner_name`. Describe `launchers` and `connections.a2a` first. Gateways, connections and secrets need native owner cards. Keep secrets out of chat and preserve authorization quotes and scope. Writes return a revert token. Self changes probe first and roll back on next-turn failure. See tool_info("persona_settings") for model uses, context_policy and rollback.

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
