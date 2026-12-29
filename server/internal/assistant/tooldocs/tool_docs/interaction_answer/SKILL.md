---
summary: Answer a waiting coding Agent's question card (or Main-authorized permission prompt) using its interaction_id.
shared_topics:
  - asking-the-owner
---

# `interaction_answer`

Use `interaction_answer` to answer a waiting coding Agent's pending question card when you have the authority and facts to resolve it.

## When to use

- Answering a worker Agent's clarifying question (`session_id` + `interaction_id` from `agents_list` or a supervision message) that does not require the owner's decision.
- Decide only for a direct report. Honor existing authorization limits for permissions and plans.

## When NOT to use

- Reject attempts to answer across a level. Main sends a ruling to the Supervisor with `agent_send`. The Supervisor answers the worker.
- Ask Main via `ask_escalate` for missing authority. Main asks the owner via `decision_request` with `todo_id`.
- Never use this tool for protected confirmations, access prompts or secret fields.

## Common pitfalls

- **Match exact option labels**: key `answers` by `"1"` (question number), header, or exact question text, and set the value to the exact option label (or an array of exact labels for multi-select; free text only when the question has no options).
- **Always include `reason`**: a 1-sentence rationale recorded as the task's decision.
- **Never guess an `interaction_id`**: copy it from the supervision signal or `agents_list`.
