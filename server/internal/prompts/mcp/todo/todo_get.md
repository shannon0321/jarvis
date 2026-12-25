Read a to-do. criterion indexes done_when from 1. Echo state_version to get only changes.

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
