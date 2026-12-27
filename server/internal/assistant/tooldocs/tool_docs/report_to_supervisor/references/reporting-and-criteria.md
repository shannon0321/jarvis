---
summary: Report kinds, criterion evidence schema, delivery levels, limits, and Supervisor vs Worker behavior in report_to_supervisor.
---

# `report_to_supervisor`: fields, limits, and examples

## Limits and field rules

- `kind` (required):
  - Worker: `done`, `blocked`, `question`, `progress`.
  - Supervisor (`leader_report_to_supervisor`): `blocked`, `question`, `progress` (`todo_id` names the single affected task).
- `text` (required): **max 300 characters** summarizing the outcome, blocker, or question + options.
- `criteria` (Worker, up to 6): `[{number (1-based), state ("pending"|"met"|"not_met"), evidence?}]`. `evidence` is required for `met` and `not_met` (command + output, link, or what is missing). Updating criteria does not accept or close the task.
- `evidence` (up to 8): links, commit SHAs, outputs, or paths proving the report.
- `decisions` (Worker, up to 6): 1-line calls made within your scope.
- `delivery` (Worker): `none` | `pr` | `merged` | `off` (deployed switched off) | `live` (deployed and verified live).
- `pr` (Worker): PR/MR URL.
- `files` (Worker, up to 5): absolute paths of files to hand over.

## Example (Worker `done`)

```json
{
  "kind": "done",
  "text": "Implemented token refresh fix and added regression tests at commit a1b2c3d4e5f6.",
  "delivery": "none",
  "criteria": [
    {"number": 1, "state": "met", "evidence": "go test -race -count=1 ./internal/auth -> PASS (0.31s)"},
    {"number": 2, "state": "met", "evidence": "sh scripts/test/check-fast.sh -> exit 0"}
  ],
  "evidence": ["commit a1b2c3d4e5f67890", "branch task/fix-refresh"]
}
```
