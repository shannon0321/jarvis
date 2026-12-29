---
summary: Ask Main for a ruling on a worker card while retaining responsibility for its answer.
shared_topics:
  - asking-the-owner
  - supervision-model
---

# `ask_escalate`

## When to use

- A Supervisor asks Main for a decision on a worker's pending card. Give the task ID, reason and recommendation. Wait for Main, then use `interaction_answer` on the original card.
- Main can check a standing authorization on its own direct cards or submit a pending rework budget for approval.

## When NOT to use

- Reject a request to forward the original card. Only Main asks the owner a separate question via `decision_request` with `todo_id`.
- A Supervisor's own question goes to Main via `report_to_supervisor(kind="question")`.

## Common pitfalls

- Escalation leaves the original assignment intact. Main replies to the Supervisor via `agent_send`.
- Resolve routine choices yourself. Never infer approval from a recommendation, progress update or silence.
