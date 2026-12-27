---
summary: Run one quick non-interactive shell command on an online computer for fast verification or inspection.
shared_topics:
  - read-pagination
---

# `machine_exec`

Use `machine_exec` to run a single quick, non-interactive shell command on an online macOS or Linux computer (default timeout 20s, max 120s).

## When to use

- Quick read-only inspections: `git status`, `git log -n 5`, checking a file, curling a health endpoint, or verifying a commit SHA/test exit status.
- Paging retained output from a prior `machine_exec` call (`machine` + `cursor`, omitting `command`).

## When NOT to use

- **Not for coding, multi-step edits, or long builds**: delegate to a coding Agent via `task_plan` or `agent_send`.
- **Not for interactive commands, sudo, or background daemons**: stdin is `/dev/null`, and the process group is terminated on completion/timeout (`nohup ... &` is killed too).
- **Not for Supervisors to modify files or ship**: a Supervisor's `machine_exec` is strictly read/test-only on computers where its workers run — never edit files, merge, push, deploy, send, or delete.

## Common pitfalls

- **Never re-run a command just to see truncated output**: pass `machine` and `cursor` without `command` (with the same `view`).
- **Keep real `exit_code` and `timed_out`**: never fabricate or hide non-zero exits.
- **Windows is unsupported**: `machine_exec` runs via login shell on macOS/Linux only.
- **Default `cwd` is `~`**: pass `cwd` explicitly when running git or project commands.
