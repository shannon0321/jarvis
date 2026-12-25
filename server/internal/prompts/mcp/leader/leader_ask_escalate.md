Pass a supervised task's pending cards up with your recommendation. A supervisor forwards to Main for review. Main can answer what it can decide and hand the cards only the Owner can decide to them with this tool. Owner answers return to the original Agents.

```json
{
  "type": "object",
  "required": ["todo_id", "reason"],
  "properties": {
    "todo_id": {
      "type": "string",
      "description": "the task's todo id (todo_…), from the supervision message"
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
      "description": "true: the user must do or decide this themselves now, so it pushes even in push grading"
    }
  }
}
```
