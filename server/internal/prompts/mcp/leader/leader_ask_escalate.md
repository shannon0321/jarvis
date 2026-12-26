Forward a supervised task's pending Agent cards to Main with your recommendation; answers return to those Agents. Your own question is not a card: use report_to_supervisor.

```json
{
  "type": "object",
  "required": ["todo_id", "reason"],
  "properties": {
    "todo_id": {
      "type": "string",
      "description": "The task's todo_ ID."
    },
    "reason": {
      "type": "string",
      "description": "What to decide and why it is theirs, one line in the owner's language (cut at 120)."
    },
    "recommend": {
      "type": "string",
      "description": "Your pick, an option label if any."
    },
    "urgent": {
      "type": "boolean",
      "description": "true: only the user can, and now: it pushes even in push grading"
    }
  }
}
```
