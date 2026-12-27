---
summary: Escalate a supervised task's pending Agent cards (or Main's open_question) upward with a recommendation and standing check.
shared_topics:
  - asking-the-owner
  - supervision-model
---

# `ask_escalate`

Use `ask_escalate` to forward a supervised task's waiting Agent cards (questions, permissions, plans) one rung upward — Supervisor to Main, or Main to the Owner — with your recommendation.

## When to use

- Forwarding a worker's waiting question/permission/plan card that you cannot resolve with `interaction_answer`.
- In Main only: queueing a supervisor's `open_question` (from `todo_get`) onto the owner's Needs you list when no live Agent card exists, returning immediately while the answer later wakes the supervisor.
- In Main only: passing `standing` per `interaction_id` so Persona can auto-resolve a card when an owner's standing authorization already covers every declared action.

## When NOT to use

- **Not for your own original question**: Supervisors report their own blockers/questions to Main with `report_to_supervisor(question)` (or ask the owner directly via native question tool); Main uses native question tool or `decision_request`.
- **Not before answering cards you CAN handle**: resolve routine worker questions with `interaction_answer` first.

## Common pitfalls

- **Keep `reason` concise (<=120 chars)** in the owner's language: state what they are deciding and why it is theirs, without internal IDs or raw paths.
- **Provide `recommend`**: pick an exact option label when options exist.
- **Use `urgent: true` sparingly**: only when immediate owner action is required (bypasses push grading).
- **After escalating as Supervisor**: end the turn and wait for Main's/Owner's answer.
