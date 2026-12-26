Edit a to-do. state goes with id alone: done (unsupervised only), open (reopen) or deleted (when asked); supervised work goes through task_review. A concern closes with state done plus report. done_when and checks need why.

```json
{
  "type": "object",
  "required": [
    "id"
  ],
  "properties": {
    "id": {
      "type": "string",
      "description": "To-do id."
    },
    "title": {
      "type": "string",
      "description": "New title."
    },
    "notes": {
      "type": "string",
      "description": "Replaces the notes; keep what matters. \"\" clears."
    },
    "remind": {
      "type": "string",
      "description": "Future time: owner's local, RFC3339 or 30m/2h/1d. \"\" clears."
    },
    "project": {
      "type": "string",
      "description": "Work-area label; reuse one. \"\" clears."
    },
    "supervisor": {
      "type": "string",
      "enum": ["agent", "main", "parent"],
      "description": "Main only: agent (Supervisor Agent), main (you) or parent (as its parent)."
    },
    "related_to": {
      "type": "array",
      "items": {"type": "string"},
      "maxItems": 32,
      "description": "Main only: replaces related todo_ IDs; [] removes."
    },
    "part_of": {
      "type": "string",
      "description": "Parent ID (goal → group → task). \"\" detaches."
    },
    "after": {
      "type": "array",
      "items": {
        "type": "string"
      },
      "description": "Replaces prerequisite todo_ IDs; [] clears."
    },
    "done_when": {
      "type": "array",
      "minItems": 1,
      "maxItems": 6,
      "items": { "type": "string" },
      "description": "The whole list, ≤300 characters each."
    },
    "effects": {
      "type": "array",
      "items": {"type": "string"},
      "description": "With done_when: irreversible actions new criteria add; [] none."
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
      "description": "Hub HTTP checks by criterion number; arg: URL, optional status/body."
    },
    "why": {
      "type": "string",
      "description": "One sentence, owner's language."
    },
    "state": {
      "type": "string",
      "enum": [
        "done",
        "open",
        "deleted"
      ],
      "description": "With id only."
    },
    "report": {
      "type": "string",
      "description": "A concern's outcome as you told the owner."
    }
  }
}
```
