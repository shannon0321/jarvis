---
summary: Escalating worker cards, queueing supervisor open_question items, and evaluating standing grants in ask_escalate.
---

# `ask_escalate`: escalation paths and `standing` checks

- `todo_id` (required): the supervised task's `todo_` ID.
- `reason` (required): one line (truncated at 120 chars) in the owner's language explaining what is being decided and why.
- `recommend`: your recommended option (exact option label if applicable).
- `urgent`: `true` only when the owner must act immediately (pushes even with push grading enabled).
- `options` (Main only, open-question mode): 1–4 answer labels when queueing a supervisor's `open_question` with no pending Agent card; omitted uses `recommend` as the sole option.
- `standing` (Main only, map keyed by `interaction_id`): declares `{proceed?, actions, target?, paths?}` describing every effect of going ahead. If an active standing authorization covers all declared actions on those paths/targets, Persona answers the card automatically; otherwise it escalates cleanly to the owner.
