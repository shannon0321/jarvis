---
summary: Declaring irreversible effects, verify vs effect phases, standing authorizations, and organization dispatch policies.
---

# `task_plan`: scope, `effects`, and `phase`

## Declaring irreversible `effects`

New tasks inherit the selected launcher and the owner's normal permission mode. Declare `effects` ONLY for irreversible actions the owner explicitly asked this task to perform:

- Allowed values: `merge`, `push` (shared/protected branch or force push), `deploy-test`, `deploy-production`, `send` (external messages/comments/tickets), `delete`, `spend`.
- Omit `effects` for tasks that only read, test, or edit their own checkout.
- An owner's standing authorization can answer confirmation cards ONLY for actions declared in `effects`; undeclared irreversible actions always require live owner approval.
- A task declaring irreversible `effects` (or unblocking one that does) cannot be closed by a Supervisor Agent alone — Main closes it on verified evidence.

## Separating `verify` and `effect` phases

- `phase: "verify"` marks a check, test, review or report task. Nobody verifies a to-do it did itself.
- A `verify` task that also declares `effects` ("merge if tests pass") is **refused** unless a standing authorization covers every declared effect on that machine and directory.
- Instead, split into two tasks:
  1. Task `#1`: `phase: "verify"` (no `effects`), checks and reports proof.
  2. Task `#2`: `phase: "effect"`, declares the approved `effects`, and sets `after: ["#1"]`. It starts only after review accepts `#1`.
- A task without `phase` performs its declared `effects` directly as requested.

## Organization policies and supervisor limits

- An organization dispatch policy may restrict certain conversations to read-only; respect the refusal instead of retrying.
- Supervisors using `task_plan` may dispatch only within their own supervised tree (`part_of` omitted uses the supervised root, or an open `todo_` ID in that tree) and may select only worker roles their policy allows.
