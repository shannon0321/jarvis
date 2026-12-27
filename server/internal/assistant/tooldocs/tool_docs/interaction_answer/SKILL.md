---
summary: Answer a waiting coding Agent's question card (or Main-authorized permission prompt) using its interaction_id.
shared_topics:
  - asking-the-owner
---

# `interaction_answer`

Use `interaction_answer` to answer a waiting coding Agent's pending question card when you have the authority and facts to resolve it.

## When to use

- Answering a worker Agent's clarifying question (`session_id` + `interaction_id` from `agents_list` or a supervision message) that does not require the owner's decision.
- In Main only: answering an Agent's permission prompt (`Allow`, `Always allow`, or `Deny`) when covered by the owner's explicit request or standing authorization.

## When NOT to use

- **Not for choices only the owner can make** (production writes, spending, outreach, deletions, subjective UX picks): forward the card via `ask_escalate` instead.
- **Not for Supervisors answering permission prompts, plan approvals, or terminal dialogs**: those belong to Main / the Owner — forward them with `ask_escalate`.
- **Not for your own questions to the owner**: use your runtime's native question tool or `decision_request` (Main) / `report_to_supervisor` (Supervisor).

## Common pitfalls

- **Match exact option labels**: key `answers` by `"1"` (question number), header, or exact question text, and set the value to the exact option label (or an array of exact labels for multi-select; free text only when the question has no options).
- **Always include `reason`**: a 1-sentence rationale recorded as the task's decision.
- **Never guess an `interaction_id`**: copy it from the supervision signal or `agents_list`.
