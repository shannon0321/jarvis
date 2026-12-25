Change a scheduled follow-up or routine in place, by its id from list_followups: give only what changes, the rest stays as it is. at, every and cron replace its timing together, as in schedule_followup (at alone makes it a one-off); enabled: false pauses it. Making work recurring or changing when it recurs needs the owner's consent. The reply lists each change before → after and the next runs: check them.

Details: .claude/skills/persona-work/references/schedules.md in the working dir.

```json
{
  "type": "object",
  "required": ["id"],
  "properties": {
    "id": { "type": "string" },
    "title": { "type": "string" },
    "icon": {
      "type": "string",
      "enum": ["sun", "moon", "read", "chat", "todo", "search"],
      "description": "as in schedule_followup"
    },
    "prompt": { "type": "string" },
    "enabled": { "type": "boolean" },
    "at": {
      "type": "string",
      "description": "RFC 3339 or 30m / 2h / 1d; with every, the next run"
    },
    "every": {
      "type": "string",
      "description": "repeat interval, e.g. 30m (5m–7d)"
    },
    "cron": {
      "type": "string",
      "description": "5-field cron instead of at/every"
    },
    "until": {
      "type": ["string", "null"],
      "description": "repeat end (RFC 3339 or 30m/2h/1d); null clears"
    },
    "new_conversation": {
      "type": "boolean",
      "description": "true: runs leave the chat it came from for a conversation of their own"
    },
    "fresh_each_run": { "type": "boolean" },
    "agent_target": {
      "type": ["object", "null"],
      "description": "as in schedule_followup; null runs it in an Assistant conversation again",
      "properties": {
        "mode": { "type": "string", "enum": ["reuse_agent", "new_agent"] },
        "machine": { "type": "string" },
        "session_id": { "type": "string" },
        "cwd": { "type": "string" },
        "launcher": { "type": "string" },
        "model": { "type": "string" },
        "effort": { "type": "string", "description": "A level the model lists, such as high." },
        "tier": { "type": "string" },
        "if_busy": { "type": "string", "enum": ["skip", "queue"] }
      },
      "required": ["mode", "machine"]
    },
    "push": { "type": "string", "enum": ["every", "asked"] },
    "inbox": { "type": "string", "enum": ["off", "every"] },
    "todo_id": {
      "type": "string",
      "description": "repeats only: supervised to-do; empty clears"
    },
    "launcher": {
      "type": "string",
      "description": "own launcher; empty follows Main chat again"
    },
    "model": { "type": "string" },
    "effort": {
      "type": "string",
      "description": "A level the model lists, such as high."
    }
  }
}
```
