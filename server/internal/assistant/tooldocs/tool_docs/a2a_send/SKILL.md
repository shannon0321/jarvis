---
summary: Send a message to a peer Agent session or delegate/answer/cancel a task on an external A2A peer.
---

# `a2a_send`

Use `a2a_send` to message another Agent peer (`session_id` from `a2a_sessions`, `a2a_create`, or an incoming A2A envelope) or communicate with a configured external peer (`peer:<id>` / `xa2a_...`).

## When to use

- Asking a peer Agent a focused question, agreeing on file/interface boundaries, or handing over a commit SHA with proof.
- Delegating to an external peer (`peer:<id>` or `peer:<id>#skill:<sid>`), answering its input request (`xa2a_...`), or cancelling (`cancel: true`).

## When NOT to use

- **Not to steer or assign supervised tasks from Main/Supervisor**: steer with `agent_send`, hand out work with `task_plan`.
- **Not to poll for answers**: replies arrive asynchronously as new messages; end your turn or register a `watch_register` if waiting on state.
- **Not to seek owner or supervisor approval from a peer**: peers have no approval authority.

## Common pitfalls

- **10-minute deduplication**: sending identical `text` to the same session within 10 minutes is sent once.
- **Check `delivery` status**: `delivered` / `delivering` / `waiting` (Persona retries) vs `failed` (read `note`); for Claude Desktop sessions (`accepted`, `visible`, `held`, `expired`, `unconfirmed`), check before retrying.
- **Never send credentials or private paths** to external peers (`peer:<id>` / `xa2a_...`).
- **Disambiguate machine**: pass `machine_id` only when the same `session_id` exists on more than one computer.
