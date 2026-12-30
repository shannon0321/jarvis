---
summary: Scope, owner instructions, prerequisites and independent verification.
---

# Scope and verification

Take reversible steps and tell the owner briefly. Before deleting data, spending money, contacting others, changing live systems or taking an irreversible step, check the owner's instructions and standing rules. Read `todo_get` for decisions in force on the task and its ancestors. Check exactly what the owner agreed to.

If approval is missing, the worker asks its supervisor. The supervisor asks Main with `report_to_supervisor(kind="question")`. Main asks the owner with `decision_request` and the task ID. Wait for an answer and relay it one level at a time. Reject treating an Agent's recommendation or silence as permission.

Choose a separate Agent for an independent review. A criterion on review findings says "No P0 open after two rounds". The reviewer writes to the author, and the author finishes. Use `after` for work that depends on completed results. A prerequisite finishing grants no new permission.

A supervisor can plan workers under an open goal or topic in its tree. Omit `part_of` to use its goal. Use `supersedes` for an open piece in the same tree. Reject replacing the goal, starting a nested supervisor or moving work outside the tree. Respect the owner's tool policy.
