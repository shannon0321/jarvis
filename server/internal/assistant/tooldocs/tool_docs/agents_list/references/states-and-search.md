---
summary: Interpreting state views, query search coverage, row metadata (reuse, model, todo, usage_limit, cards), and launcher health.
---

# `agents_list`: states, search, and row metadata

## State views (`state`)

- `active` (default): Active work and waiting cards, then up to ten Free Agents ranked by recent work, including reusable Agents on recently closed to-dos.
- `needs_you`: waiting for an answer or permission approval (shows options and `interaction_id` for `interaction_answer`).
- `working` / `unread` / `idle` / `ended` (includes older stops) / `done` (finished within 24h) / `muted` / `archived` (restorable via `agent_archive(restore: true)`) / `all` (everything including external histories and archives).

## Search (`query`)

- A non-empty `query` without `state` searches live and archived rows (including older offline Agents). Add `state` or `machine` to narrow explicitly.
- Every word must match somewhere in title, project/path, conclusion, last reply, or recent messages. If history coverage is marked incomplete, narrow by `machine` or `state` and search again.

## Reading row annotations

- `launcher=`, `model=`, `effort=`: active runtime and model (avoid reusing Agents on retired models).
- `context=`: context window fill ratio.
- `todo=`: active or last closed to-do ID.
- `reuse=`: `yes` (live, or resumed when named; `stop=` explains why it stopped), or who else can bring it back (`stop=user`: only the owner).
- `usage_limit` (with `resets_at`): stopped due to provider quota/usage limit.
- `ultracode=on|off`: Claude Code multi-agent workflow mode; when `on`, wait for workflow results without nudging.
- **Waiting cards**: listed below the Agent line with `interaction_id` and options (`interaction_answer` for questions or Main's `Allow`/`Always allow`/`Deny` on permissions).
- **Footer**: lists launchers that failed their last health check per machine.
