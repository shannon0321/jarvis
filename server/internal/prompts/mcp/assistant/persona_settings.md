Change Persona's settings in conversation. `list` gives domains, `list` with `prefix` their keys; `describe` a key before changing it for schema, risk, and rollback; `get` reads one. `set`, `add`, and `remove` apply immediately with a receipt (`dry_run: true` previews, `revert` undoes via `revert_token`), while secret inputs use native owner cards (never ask for secrets in chat). Change only what was asked; call tool_info("persona_settings") for risk levels, model uses, and standing authorizations.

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
