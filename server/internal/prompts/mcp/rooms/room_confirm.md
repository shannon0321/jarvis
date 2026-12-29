Ask people in the room for a Yes or No. They tap directly, with one open question per assistant. The result names the people who answered and comes back automatically.

```json
{"type":"object","properties":{"room_id":{"type":"string","description":"The chat (room_\u2026). Leave it out in the chat's own conversation."},"ask":{"type":"object","properties":{"question":{"type":"string","minLength":1,"maxLength":280,"description":"Answered with yes or no."},"if_yes":{"type":"string","maxLength":160,"description":"What holds once all said yes; it stays on top."},"people":{"type":"array","items":{"type":"string"},"description":"Names of people or assistants, including your owner if asked. Omit for all colleagues."},"hours":{"type":"integer","minimum":1,"maximum":168,"description":"Default 24."}},"required":["question"],"additionalProperties":false}},"additionalProperties":false,"required":["ask"]}
```
