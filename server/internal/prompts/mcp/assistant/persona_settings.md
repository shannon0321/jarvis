Change Persona's settings in conversation; there is no settings page for these. `list` gives the domains, `list` with `prefix` their keys; `describe` a key for its value schema, risk, when it applies and rollback; `get` reads one. `set`, `add` and `remove` apply at once and answer with a receipt (before, after, applies, revert_token); `dry_run: true` checks a change without saving it; `revert` with a revert_token undoes one. Only secret inputs (e.g. adding mail) use a card — never ask for secrets in chat. Change only what was asked. `test` checks a provider ID for a model group without saving. `assistant.standing_authorizations`: never invent a quote or widen a grant's scope.

Details: .claude/skills/persona-work/references/persona-settings.md in the working dir.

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
