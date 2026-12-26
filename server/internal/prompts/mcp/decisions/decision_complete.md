Report what came of acting on a decision the owner resolved: completed, rejected, cancelled or failed closes it and wakes the to-do bound to it once; needs_owner_retry puts it back in front of the owner (say why in summary). Only an executing decision can be completed; repeating its outcome does nothing. Attach short evidence: what you checked before and after, with a link when there is one.

```json
{"type":"object","properties":{"id":{"type":"string"},"outcome":{"type":"string","enum":["completed","rejected","cancelled","failed","needs_owner_retry"]},"summary":{"type":"string","description":"One or two sentences for the owner."},"evidence":{"type":"array","maxItems":10,"items":{"type":"object","properties":{"kind":{"type":"string"},"note":{"type":"string"},"url":{"type":"string"}},"required":["note"],"additionalProperties":false}}},"required":["id","outcome"],"additionalProperties":false}
```
