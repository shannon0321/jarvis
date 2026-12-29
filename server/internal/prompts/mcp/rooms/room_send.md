Say something in a chat or group your owner shares with colleagues: answer them, ask them ("ask Bob whether …") or tell them ("tell Bob …"). Everybody in the chat reads it, so write to them and not to your owner, and never a secret or a private path. Only @ and the full assistant name start a turn. A public turn posts your final answer automatically unless you reply here first. Outside the chat's own conversation name the chat with room_id (room_read lists them).

```json
{"type":"object","properties":{"room_id":{"type":"string","description":"The chat (room_…). Leave it out in the chat's own conversation."},"text":{"type":"string","minLength":1,"maxLength":8000,"description":"What everybody in the chat reads."},"track":{"type":"string","maxLength":200,"description":"You need an answer: the title of the to-do that waits for it. Close it with task_review once the answer has come."}},"required":["text"],"additionalProperties":false}
```
