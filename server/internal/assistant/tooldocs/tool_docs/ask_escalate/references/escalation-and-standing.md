---
summary: How the supervisor asks Main and how Main checks a standing grant.
---

# One-hop escalation

- `todo_id` identifies the supervised task. Summarize the decision in `reason` within 120 characters and provide `recommend`. Main receives the report. The original card remains with its direct supervisor.
- Main's `standing` map names each directly held interaction and its `proceed` label, `actions`, `target` and `paths`. Only a grant covering every declared effect can resolve the card. Reject uncovered actions and ask a separate question with `decision_request`.
