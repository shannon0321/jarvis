Send a peer Agent a text message; replies arrive as new messages. Say what you need and by when. delivery: delivered (in its conversation), delivering (handed over, or resuming it), waiting (Persona retries and tells you if it gives up) or failed (note says why); a Claude Desktop session answers accepted (queued), visible (in the conversation), held (needs approval), expired or unconfirmed (check before retrying). The same text to the same session within ten minutes is sent once. peer:<id> (or peer:<id>#skill:<sid>) delegates a task: the reply gives its xa2a_ task_id and state, and the report comes back to your to-do or this conversation by itself. An xa2a_ task_id answers the Agent waiting for your input; with cancel true it withdraws the task (text says why). Credentials and private paths are never sent out.

```json
{
  "type": "object",
  "additionalProperties": false,
  "required": ["session_id", "text"],
  "properties": {
    "session_id": {"type": "string", "description": "From a2a_sessions, a2a_create, or a message the session sent you; peer:<id> or peer:<id>#skill:<sid> for an external Agent; an xa2a_ task_id for a task you delegated."},
    "text": {"type": "string", "maxLength": 12000, "description": "The message."},
    "machine_id": {"type": "string", "description": "Only when the session_id is on more than one computer."},
    "intent": {"type": "string", "enum": ["send_message", "remind_review", "query_context", "recall_message", "custom"], "description": "peer:<id> only."},
    "input": {"type": "object", "description": "peer:<id> or xa2a_ only: structured data for the task."},
    "callback_ref": {"type": "object", "description": "peer:<id> only: where its report goes; default your to-do, else this conversation.", "properties": {"kind": {"type": "string", "enum": ["todo", "decision", "inbox", "conversation"]}, "id": {"type": "string"}}, "required": ["kind", "id"], "additionalProperties": false},
    "cancel": {"type": "boolean", "description": "xa2a_ only: withdraw the task."}
  }
}
```
