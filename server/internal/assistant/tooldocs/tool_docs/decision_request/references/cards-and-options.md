---
summary: Structuring question, options, recommend, context, todo_id, and key for clean non-blocking owner cards.
---

# `decision_request`: crafting effective cards

- `question` (required): one plain-language sentence in the owner's language stating the exact decision.
- `options` (required): 1–4 concise answer labels (<=500 chars each) in the owner's language.
- `recommend`: exact option text or 1-based index (`"1"`) of your recommended pick.
- `context`: 2–3 sentences explaining impact and trade-offs (no internal IDs or raw file paths).
- `todo_id`: optional open `todo_` ID where Persona records the owner's final choice (the answer still wakes Main).
- `key`: stable name for this decision so a later call with the same `key` refreshes the existing open card instead of creating a duplicate.

## Example

```json
{
  "question": "Should we roll out the new session layout to all devices today?",
  "options": ["Roll out now", "Wait until tomorrow morning", "Keep current layout"],
  "recommend": "1",
  "context": "All automated checks and light/dark browser screenshots are verified. Rolling out now updates active pages with zero interruption to running Agents.",
  "todo_id": "todo_0123456789abcdef",
  "key": "session-layout-rollout"
}
```
