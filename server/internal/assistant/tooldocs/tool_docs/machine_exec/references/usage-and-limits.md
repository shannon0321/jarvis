---
summary: Execution environment, output caps, cursor paging, timeout bounds, and Supervisor read-only limits in machine_exec.
---

# `machine_exec`: execution details and limits

- Runs in the user's login shell (`$SHELL -lc` on macOS, `bash -lc` on Linux) with `stdin=/dev/null`, `TERM=dumb`, `NO_COLOR=1`, `GIT_TERMINAL_PROMPT=0`.
- `timeout_seconds`: default `20`, range `1`–`120`. The entire process group receives `TERM` then `KILL` on timeout or cancellation.
- Output streams are bounded per call (`max_bytes` 4–65536, `view: "head" | "tail"`). When truncated, Persona returns `next_cursor`; pass `machine` + `cursor` (with the same `view`, omitting `command`) to read more without re-executing.
- **Supervisor scope**: `leader_machine_exec` is restricted to computers hosting that supervisor's workers and must only inspect or run read-only verification commands.
