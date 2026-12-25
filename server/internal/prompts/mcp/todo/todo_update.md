Edit to-do metadata, supervisor, criteria or hub checks. Criteria and checks require why.

Use state alone: done for unsupervised items, open to reopen or deleted when asked. Close concerns with done and report. Use task_review for supervised work.

```json
{
  "type": "object",
  "required": [
    "id"
  ],
  "properties": {
    "id": {
      "type": "string",
      "description": "To-do id from todo_list."
    },
    "title": {
      "type": "string",
      "description": "the new title"
    },
    "notes": {
      "type": "string",
      "description": "Replacement notes; retain anything still needed. \"\" clears."
    },
    "remind": {
      "type": "string",
      "description": "Future reminder (user time zone/RFC3339 or 30m/2h/1d); a new time notifies again. \"\" clears."
    },
    "project": {
      "type": "string",
      "description": "Reuse the existing work-area label if clear. \"\" clears."
    },
    "supervisor": {
      "type": "string",
      "enum": ["agent", "main", "parent"],
      "description": "Main only, any time: who supervises it and its subtasks. agent: a Supervisor Agent. main: you. parent: as its parent. Workers go on."
    },
    "related_to": {
      "type": "array",
      "items": {"type": "string"},
      "maxItems": 32,
      "description": "Main conversation only: replace its direct relations with these todo_ IDs; [] removes them, omit keeps them."
    },
    "part_of": {
      "type": "string",
      "description": "Parent task ID; at most goal → group → task. Preserves after. \"\" detaches."
    },
    "after": {
      "type": "array",
      "items": {
        "type": "string"
      },
      "description": "Replace prerequisites with todo_ IDs. [] clears."
    },
    "done_when": {
      "type": "array",
      "minItems": 1,
      "maxItems": 6,
      "items": { "type": "string" },
      "description": "Full list of 1–6 checkable results."
    },
    "effects": {
      "type": "array",
      "items": {"type": "string"},
      "description": "task_plan effects new criteria add; [] for none."
    },
    "checks": {
      "type": "array",
      "maxItems": 12,
      "items": {
        "type": "object",
        "required": ["criterion", "kind"],
        "properties": {
          "criterion": { "type": "integer", "minimum": 1 },
          "kind": { "type": "string", "enum": ["http"] },
          "arg": { "type": "string" }
        }
      },
      "description": "Replace the checks of these criterion numbers (of the resulting list); http takes a URL, optional status/body match."
    },
    "why": {
      "type": "string",
      "description": "One sentence in the owner's language; required with done_when or checks."
    },
    "state": {
      "type": "string",
      "enum": [
        "done",
        "open",
        "deleted"
      ],
      "description": "With id only, plus report to close a concern."
    },
    "report": {
      "type": "string",
      "description": "a concern's outcome as you told the user (state done)"
    }
  }
}
```
