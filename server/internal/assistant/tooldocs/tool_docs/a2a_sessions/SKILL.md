---
summary: Discover reachable peer Agent sessions, external A2A peers, and available a2a_create model presets.
---

# `a2a_sessions`

Use `a2a_sessions` to list reachable peer Agent sessions (with their session IDs and addresses), configured external A2A peers, and optionally available model/tier presets (`presets: true`) before calling `a2a_send`, `a2a_read`, or `a2a_create`.

## When to use

- Checking whether a warm peer session already exists before spawning a new one with `a2a_create`.
- Looking up `tier` / launcher / model presets (`presets: true`) for `a2a_create`.
- Finding external `peer:<id>` targets.

## When NOT to use

- **Not in Main/Supervisor to manage supervised coding Agents**: use `agents_list` (which exposes `todo=`, `reuse=`, waiting cards, and launcher health).

## Common pitfalls

- Pass `presets: true` whenever you need exact tier or model names before calling `a2a_create`.
- Filter with `query` or `machine_id` when many sessions are active.
- Offline sessions are left out. Pass `prefix`, the start of the session ID, to find one of the last 24 hours; a message to it resumes it.
