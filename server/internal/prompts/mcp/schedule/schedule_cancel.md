Cancel a scheduled follow-up or routine by id (from list_followups). Confirm with the owner first unless they asked for it.

```json
{
  "type": "object",
  "required": ["id"],
  "properties": {
    "id": {
      "type": "string"
    }
  }
}
```
