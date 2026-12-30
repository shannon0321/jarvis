Post public text or a shared task action. Only a message or handoff with a full assistant @ requests work. Use task instead of outcome, track and outer room_task_id. Check the receipt. Keep secrets and paths private.

```json
{
  "type":"object","required":["text"],"additionalProperties":false,
  "properties":{
    "room_id":{"type":"string"},
    "text":{"type":"string","minLength":1,"maxLength":8000},
    "reply_to":{"type":"string","description":"Public line ID to quote."},
    "track":{"type":"string","maxLength":200,"description":"Local follow-up title."},
    "outcome":{"type":"string","enum":["conclusion","message"]},
    "room_task_id":{"type":"string"},
    "task":{"type":"object","required":["op"],"additionalProperties":false,"properties":{
      "op":{"type":"string","enum":["create","join","update","handoff","wait_human","block","done","cancel"]},
      "room_task_id":{"type":"string"},
      "if_rev":{"type":"integer","minimum":1},
      "if_updated_seq":{"type":"integer","minimum":1},
      "title":{"type":"string","maxLength":80},
      "goal":{"type":"string","maxLength":280},
      "acceptance":{"type":"string","maxLength":280},
      "human_reply":{"type":"string"},
      "step_id":{"type":"string"},
      "links":{"type":"array","items":{"type":"object","required":["label","url"],"properties":{"label":{"type":"string"},"url":{"type":"string"}},"additionalProperties":false}}
    }}
  }
}
```
