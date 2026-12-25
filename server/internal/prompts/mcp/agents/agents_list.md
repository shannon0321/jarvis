Find coding Agents, active first. Finished unread Agents of closed to-dos count under Idle or Ended (state unread or a search shows them). View-only histories from other programs are hidden unless they work or need you. Check reuse and model before following up. kind "conversations" finds a Persona chat.

Details: .claude/skills/persona-work/references/agents-and-machines.md in the working dir.

```json
{
  "type": "object",
  "properties": {
    "state": {
      "type": "string",
      "enum": ["active", "needs_you", "working", "unread", "idle", "ended", "done", "muted", "archived", "all"],
      "description": "Omit with query to search all unarchived Agents; active: current work; ended adds older stops; all adds archives."
    },
    "machine": {
      "type": "string",
      "description": "Agent machine ID or name."
    },
    "include_external": {
      "type": "boolean",
      "description": "Also list view-only histories from other programs (state all and query do too)."
    },
    "include_status": {
      "type": "boolean",
      "description": "Main Chat only: also list open to-dos and computers."
    },
    "query": {
      "type": "string",
      "description": "Agents: words in title, project, path, conclusion, last reply or recent history. Conversations: title or last message."
    },
    "kind": {
      "type": "string",
      "enum": ["agents", "conversations"],
      "description": "Default agents."
    },
    "include_archived": {
      "type": "boolean",
      "description": "Conversations: include archives."
    },
    "limit": {
      "type": "integer",
      "description": "Conversations only; default 30, max 100."
    }
  }
}
```
