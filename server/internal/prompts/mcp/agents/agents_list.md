Find coding Agents (default) or Persona assistant conversations (kind: "conversations"). Active work and waiting cards appear first, followed by up to ten Free Agents available for related work. Use query to find older and archived Agents. reuse= says whether one can go on: name it in task_plan's agent. Call tool_info("agents_list") for state views and search coverage.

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
