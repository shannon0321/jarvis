Archive a coding agent's session (from agents_list) when the user asks to archive or tidy up agents: it moves to Archived in Persona and nothing is deleted (never remove a session any other way). Where the agent's own tool has an archive (Codex), Persona archives it there too; the result says native: done / pending / unsupported. The agent stays open on its computer unless `close`, which also closes its agent and terminal tab (no card; the transcript stays, stopped until resumed) — only when the user asks to close it too. A busy agent is refused and nothing changes: working, waiting for an answer or background work, and for close also a /loop, queued messages or a server it runs. When the close does not happen the session stays archived and open, and the result says why: tell the user exactly that, not that it was closed. `force` implies close; pending questions, permissions and plans are rejected or cancelled, never allowed, and a failed close leaves it visible. Not for Persona conversations.

```json
{
  "type": "object",
  "required": [
    "session_id"
  ],
  "properties": {
    "session_id": {
      "type": "string",
      "description": "the agent's session id, or at least its first 8 characters"
    },
    "force": {
      "type": "boolean",
      "description": "cancel the pending request and close a blocked Agent before archiving; only when the user asks; never approve its pending request"
    },
    "close": {
      "type": "boolean",
      "description": "also close its agent on the computer (no card); default false: archive only"
    },
    "restore": {
      "type": "boolean",
      "description": "true: bring an archived one (agents_list state archived) back; reopens nothing on the computer"
    }
  }
}
```
