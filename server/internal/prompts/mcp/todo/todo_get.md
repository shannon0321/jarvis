Read the authoritative brief, numbered done_when, Agents, questions, review state and current owner decisions on parent tasks. Repeat with id and state_version alone for changes. Use include_* to reread details or criterion/brief to narrow the view. Reread after spec edits before task_review. See tool_info("todo_get") for evidence.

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
