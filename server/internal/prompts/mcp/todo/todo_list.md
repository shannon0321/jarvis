List to-dos, open concerns, and pending plans (open by default, pinned first) with dates, stage, PR links, and why an item needs the owner. Omit with_agents when searching so both personal items and Agent-backed tasks appear; inspect details with todo_get and withdraw pending plan_ items via task_review(close). Call tool_info("todo_list") for filters and sorting.

```json
{
  "type": "object",
  "properties": {
    "status": {
      "type": "string",
      "enum": [
        "open",
        "done",
        "all"
      ],
      "description": "Default: open."
    },
    "with_agents": {
      "type": "boolean",
      "description": "true: with agents (tasks); false: user's own."
    },
    "include_notes": {
      "type": "boolean",
      "description": "Include short note excerpts. Default false."
    },
    "query": {
      "type": "string",
      "description": "Title, note or pending plan ID."
    },
    "kind": {
      "type": "string",
      "enum": [
        "todo",
        "concern"
      ],
      "description": "todo or user-raised concerns awaiting their reported outcome; omitted includes both."
    },
    "since": {
      "type": "string",
      "description": "From this time of sort's field (updated by default): RFC 3339, a day 2026-12-07, or ago: 24h, 7d, 2w."
    },
    "sort": {
      "type": "string",
      "enum": [
        "default",
        "updated",
        "created",
        "done"
      ],
      "description": "default: open first, pins, newest made; others: newest first by that time."
    },
    "needs_owner": {
      "type": "boolean",
      "description": "true: the next move is the owner's (a decision, a card, held delivery, a failed start, an interruption no supervisor can recover, or their own to-do)."
    },
    "limit": {
      "type": "integer",
      "description": "Per page: default 50, max 200."
    },
    "cursor": {
      "type": "string",
      "description": "The next page's cursor, from the previous page's last line."
    }
  }
}
```
