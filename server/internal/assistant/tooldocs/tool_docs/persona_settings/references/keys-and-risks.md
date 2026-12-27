---
summary: Reading domains/keys, risk levels (normal/sensitive/self/secret), receipts, dry_run, revert_token, and extension switches.
---

# `persona_settings`: reading, risk levels, receipts, and extensions

## Workflow

- `list` (default): returns setting domains (`assistant`, `agents`, `models`, `ui`, `extension`, ...) with key counts; pass `prefix` (e.g. `"assistant."`) to list that domain's keys and actions. Neither reveals values.
- `describe` + `key`: returns description, value JSON Schema, risk level, apply behavior, preflight checks, rollback method, and live value. Always call `describe` before changing a key.
- `get` + `key`: reads the full current value (reading is free).
- `set`, `add`, `remove`: apply immediately for non-secret settings and return a `receipt:` line with `key`, `before`, `after`, `applies`, and `revert_token`.
- `revert` + `value: "<revert_token>"`: restores the prior value through the same validation checks.
- `dry_run: true`: validates a change (including card text and role diffs) without saving; hub-owned or extension-owned settings take no dry run and return `before → after` directly.

## Risk levels

- `normal`: applies immediately.
- `sensitive`: waits for the owner's native confirmation card.
- `self` (Main's own model, launcher, or computer): verified live before saving, placed on probation until the next Main turn succeeds, and auto-reverted to last known good on failure.
- `secret`: entered by the owner on a protected card, never typed in chat or passed in tool arguments.

## What settings cover

- Assistant behavior (`assistant.*`): tasks, supervision/close-out, idle compaction and release, folds, Main's computer and launcher, About Me (`assistant.notes`), and standing authorizations.
- Session triage (`agents.triage.*`), saved prompts, start page/sidebar, Inbox rules (`inbox.rules`), mail accounts (`mail.accounts`).
- Extensions (`extension.<id>`), download mirrors, hub update settings (`hub.*`), device notifications (`notifications.devices`), per-CLI settings (`agent_settings.<cli>`), computers (`machines.*`), display (`agents.display`), and knowledge store (`knowledge.store`, never with credentials).

## Extensions (`extension.<id>`)

- Each extension has an independent `enabled` switch shown by `list` and `get`. While `enabled: false`, it runs nothing and exposes no tools regardless of its machine list.
- `set` accepts only changed fields: `{"enabled": true}`, `{"enabled": true, "machines": ["<machine_id>"]}`, or `null` to reset a field to default.
- Switching an extension takes effect immediately and notifies running conversations with the added/removed tools. Dependent extensions must be disabled before their prerequisites.
