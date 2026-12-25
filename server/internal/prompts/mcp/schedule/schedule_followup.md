Schedule work for later: a one-off reminder or follow-up (at), a repeat (every, 5m–7d), or a routine at a time of day, week or month (a 5-field cron in the owner's time zone, "0 8 * * 1-5" for weekdays at 8:00; a routine usually wants new_conversation: true). It runs in this chat, in a chat of its own each run, or on an Agent (agent_target). Make prompt self-contained and check the next runs in the reply. Recurring work needs the owner's consent. To change one, use schedule_update.

Details: .claude/skills/persona-work/references/schedules.md in the working dir.

```json
{
  "type": "object",
  "required": ["prompt"],
  "properties": {
    "todo_id": {
      "type": "string",
      "description": "repeats only: supervised to-do; empty clears"
    },
    "fresh_each_run": { "type": "boolean" },
    "at": {
      "type": "string",
      "description": "RFC 3339 or 30m / 2h / 1d; with every, the first run"
    },
    "every": {
      "type": "string",
      "description": "repeat interval, e.g. 30m (5m–7d)"
    },
    "cron": {
      "type": "string",
      "description": "5-field cron instead of at/every"
    },
    "prompt": {
      "type": "string"
    },
    "title": {
      "type": "string"
    },
    "icon": {
      "type": "string",
      "enum": ["sun", "moon", "read", "chat", "todo", "search"],
      "description": "list mark: sun morning, moon evening, read report, chat meeting, todo to-do review, search check"
    },
    "new_conversation": {
      "type": "boolean"
    },
    "agent_target": {
      "type": ["object", "null"],
      "description": "reuse_agent: machine+session_id; new_agent: machine+cwd (reused unless fresh_each_run)",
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
    "push": {
      "type": "string",
      "enum": ["every", "asked"],
      "description": "every (default), or asked: only what a run notifies"
    },
    "inbox": {
      "type": "string",
      "enum": ["off", "every"],
      "description": "only when owner asked for Inbox rows"
    },
    "until": {
      "type": ["string", "null"],
      "description": "repeat end (RFC 3339 or 30m/2h/1d); null clears"
    },
    "launcher": {
      "type": "string",
      "description": "own launcher (needs new_conversation: true)"
    },
    "model": {
      "type": "string"
    },
    "effort": {
      "type": "string",
      "description": "A level the model lists, such as high."
    }
  }
}
```
