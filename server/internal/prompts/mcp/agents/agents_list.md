Find coding Agents, active first; a line says reuse= (agent_send, or only the owner's Resume), model=, todo= and a waiting question's interaction id. Finished unread Agents of closed to-dos sit under Idle or Ended. View-only histories from other programs are hidden unless they work or need you. kind "conversations" finds a Persona chat.

```json
{
  "type": "object",
  "properties": {
    "state": {
      "type": "string",
      "enum": ["active", "needs_you", "working", "unread", "idle", "ended", "done", "muted", "archived", "all"],
      "description": "Default active; a query alone searches all unarchived; ended adds older stops; all adds archives."
    },
    "machine": {
      "type": "string",
      "description": "Machine ID or name."
    },
    "include_external": {
      "type": "boolean",
      "description": "Also view-only histories from other programs (as state all and query do)."
    },
    "include_status": {
      "type": "boolean",
      "description": "Main only: add open to-dos and computers."
    },
    "query": {
      "type": "string",
      "description": "Words in title, project, path, conclusion, last reply or history (conversations: title or last message)."
    },
    "kind": {
      "type": "string",
      "enum": ["agents", "conversations"],
      "description": "Default agents."
    },
    "include_archived": {
      "type": "boolean",
      "description": "kind conversations only: include archives."
    },
    "limit": {
      "type": "integer",
      "description": "kind conversations only; default 30, max 100."
    }
  }
}
```
