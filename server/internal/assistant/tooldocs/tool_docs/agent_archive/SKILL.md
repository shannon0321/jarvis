---
summary: Archive, restore, or (when explicitly asked) close a coding Agent's session and terminal tab.
---

# `agent_archive`

Use `agent_archive` to tidy up coding Agent sessions in Persona's sidebar (`archive` / `restore`) or close an idle Agent's terminal when the owner explicitly asks.

## When to use

- Archiving a finished coding Agent (`session_id`) to hide it from the active sidebar without deleting transcripts.
- Restoring an archived Agent (`restore: true`, never paired with `close` or `force`).
- Closing an idle Agent and its terminal tab (`close: true`, or `force: true`) **only when the owner explicitly requested closing**.

## When NOT to use

- **Not for Persona assistant conversations**: `agent_archive` is for coding Agents only.
- **Not to stop a running turn**: use `agent_send(interrupt: true)` instead.
- **Not without explicit owner approval for `close` / `force`**: archiving hides the list entry; closing kills the live process/tab.

## Common pitfalls

- **Busy Agents are refused cleanly**: working, waiting for an answer, background work, queued messages, `/loop`, or a running server block archiving/closing. Report the exact refusal reason instead of claiming it closed.
- **`restore: true` cannot combine with `close` or `force`**.
- **Native Codex archive**: Persona also archives natively when supported and reports `native: done | pending | unsupported`.
