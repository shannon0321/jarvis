---
summary: Reading criterion_evidence, state_version deltas, report cursors, and related history with todo_get.
---

# `todo_get`: inspecting state efficiently

- `id` (required): exact `todo_...` ID.
- `state_version`: echo the previous `state_version` to receive only changes since your last read.
- `brief: true`: compact summary without verbose sections.
- `criterion`: 1-based index into `done_when` to inspect one criterion and its evidence.
- `include_notes`: include full notes body.
- `include_evidence`: include full `criterion_evidence` records (including `subject_fingerprint`, `policy`, and `reusable` for `task_review` verification reuse).
- `include_reports` + `report_cursor`: read the newest 5 supervisor/worker reports whole and paginate older ones.
- `include_related_history`: include summaries of linked `related_to` tasks when coordinating across tracks.
