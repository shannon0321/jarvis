---
summary: Queue a non-blocking decision card on the owner's Needs you list with 1-4 options and a recommendation (Main only).
shared_topics:
  - asking-the-owner
---

# `decision_request`

Use `decision_request` (Main only) to place a non-blocking decision card on the owner's Needs you list so you can continue other work while waiting for their answer.

## When to use

- When only the owner can decide (irreversible action, trade-off, subjective choice). Link the task by `todo_id`. Acknowledge their answer in Main and coordinate any other machines before relaying to your direct report.
- Updating an already-open card with fresh context using the same `key`.

## When NOT to use

- Reject requests to pass through a worker card. Give your own context and ask in the owner's language.
- **Not for reversible steps you can do as recommended**: do reversible work and report it in one line.
- **Not for secrets**: use `persona_settings` secret cards.

## Common pitfalls

- **Use plain owner language**: no internal IDs, raw file paths, or jargon in `question`, `options`, or `context`.
- **Provide 1–4 concrete options** (<=500 chars each) and always set `recommend` (option text or 1-based number).
- **Do not ask again after queueing**: the owner's answer returns automatically as a `<persona-decision-resumed />` message and is recorded on `todo_id` when supplied.
- **Never put secrets or raw tokens inside a decision card.**
- One yes covers the goal. Name the steps it covers and what would make you ask again.
