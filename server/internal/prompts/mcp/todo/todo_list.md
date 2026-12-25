List to-dos and pending plans, open by default with pinned work first. Each line has its created, updated and done dates, stage, PR and why it needs the owner. Read details with todo_get. Withdraw your own pending plan_ with task_review close. For "what of last week is unfinished": since and until with sort.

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
    "pinned": {
      "type": "boolean",
      "description": "true: only tasks the owner pinned."
    },
    "query": {
      "type": "string",
      "description": "Title, note or pending plan ID."
    },
    "project": {
      "type": "string",
      "description": "Project label."
    },
    "exclude_project": {
      "type": ["string", "array"],
      "items": {"type": "string"},
      "description": "A project label, or a list, to leave out."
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
    "until": {
      "type": "string",
      "description": "Before this time, read like since; a day counts whole."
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
    "has_repos": {
      "type": "boolean",
      "description": "true: linked to a repository or PR; false: neither."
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
