Record how you dealt with Inbox items: handled (answered, delegated or settled; it leaves the open list), archived (filed without action) or open again. Add a short triage_note for the owner and link what it led to. item_ids marks several items alike and answers with updated_count and the failed ones only.

```json
{"type":"object","properties":{"item_id":{"type":"string"},"item_ids":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":50,"description":"Several items to mark the same way, with or instead of item_id."},"state":{"type":"string","enum":["handled","archived","open"]},"triage_note":{"type":"string","maxLength":500,"description":"One line the owner reads, e.g. what you replied or decided."},"handled_by":{"type":"string","description":"Default assistant."},"linked_a2a_task_id":{"type":"string","description":"The xa2a_… task a2a_send delegated for it."},"linked_todo_id":{"type":"string"}},"required":["state"],"additionalProperties":false}
```
