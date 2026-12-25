Pass a supervised task's pending cards up to Main with your recommendation. Main answers what it can decide and hands the Owner the rest. The answers return to the original Agents.

```json
{
  "type": "object",
  "required": ["todo_id", "reason"],
  "properties": {
    "todo_id": {
      "type": "string",
      "description": "from the supervision message"
    },
    "reason": {
      "type": "string",
      "description": "in a sentence, in the user's language: what they are to decide and why it is theirs"
    },
    "recommend": {
      "type": "string",
      "description": "the option you recommend, in a line (an option's label when there is one)"
    },
    "urgent": {
      "type": "boolean",
      "description": "true: only the user can, and now: it pushes even in push grading"
    }
  }
}
```
