Read one to-do's authoritative brief, 1-based done_when criteria, linked Agents, open questions, and review state. Echo state_version to receive only changes since your last check, or pass criterion/brief/include_* flags to keep output compact. Always re-read todo_get after specification edits before task_review; call tool_info("todo_get") for evidence fields.

```json
{
  "type": "object",
  "required": [
    "id"
  ],
  "properties": {
    "brief": {"type":"boolean"},
    "criterion": {"type":"integer","minimum":1},
    "report_cursor": {"type":"string"},
    "id": {
      "type": "string",
      "description": "todo_…"
    },
    "state_version": {
      "type": "string"
    },
    "include_notes": {
      "type": "boolean"
    },
    "include_evidence": {
      "type": "boolean"
    },
    "include_reports": {
      "type": "boolean",
      "description": "newest 5 reports whole"
    },
    "include_related_history": {
      "type": "boolean"
    }
  }
}
```
