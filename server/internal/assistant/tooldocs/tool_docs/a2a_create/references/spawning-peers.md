---
summary: Parameters, tier selection, cross-machine cwd rules, and spawn bounds for a2a_create.
---

# `a2a_create`: spawning peer Agents

- `prompt` (required, max 12,000 chars): complete assignment and expectations.
- `title` (max 60 chars): short one-line title (no model or machine names).
- `machine_id` + `cwd`: defaults to caller's machine and directory; another `machine_id` requires an absolute `cwd` (`create_dir: true` creates only the final missing folder).
- `tier` / `launcher` / `model` / `effort`: inspect presets via `a2a_sessions(presets: true)`. Pass an exact listed `model` ID (including any `vendor/` or `[1m]` suffix) only when overriding the default.
- `scope` & `deliverable` (max 1,000 chars each): crisp boundary of what the peer owns and must hand back.
- `max_turns`: optional cap on managed inputs including the opening prompt.
- `fanout_limit` (5–16): raises the default cap of 4 active peer children.
- Returns the new peer's address (`persona://session/<machine_id>/<session_id>`), which you pass to `a2a_send` or `a2a_read`.
