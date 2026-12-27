---
summary: Structuring answers keys/values, permission responses, and deciding between interaction_answer vs ask_escalate.
---

# `interaction_answer`: answering worker cards

- `session_id`: Agent session ID (8+ char prefix).
- `interaction_id`: exact card ID from `agents_list` or the supervision message.
- `answers`: JSON object mapping each question key (`"1"`, header, or exact question text — exact text wins) to:
  - exact option label string for single-select,
  - array of exact option labels for multi-select,
  - free-form string only when the question has no predefined options.
- `reason`: one-sentence explanation recorded on the to-do's decision log.
- **Permission cards (Main only)**: answer with `{"1": "Allow"}`, `{"1": "Always allow"}`, or `{"1": "Deny"}` only when authorized; otherwise call `ask_escalate`.

## Example

```json
{
  "session_id": "a1b2c3d4",
  "interaction_id": "ix_0123456789ab",
  "answers": {"1": "Keep existing API signature"},
  "reason": "Matches the task brief's backward-compatibility constraint."
}
```
