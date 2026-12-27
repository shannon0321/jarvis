---
summary: All six watch_register kinds (event, process, file, http, command, webhook), valid states, machine targeting, and JSON examples.
---

# `watch_register`: condition kinds, states, and examples

## Supported `kind` values

1. **`event`** — watches Persona control-plane state:
   - `subject: "todo_id"`, `subject_id: "todo_..."`: observed states include `"open"`, `"done"`, `"missing"`, or supervised control phases (such as `"working"`, `"pending_review"`, `"waiting_human"`, `"parked"`).
   - `subject: "session_id"`, `subject_id`: pass a listed `machine/session_id` or a bare `<session_id>` with `machine` (not a URL). Missing or deleted sessions are rejected at registration; already-matched registrations resolve immediately without a duplicate wake. Target `"idle"` matches `done`/`idle`; `"finished"` or `"ended"` also matches abnormal termination (`offline`, `interrupted`, `archived`, `deleted`).
   - `subject: "lease_id"`, `subject_id: "<lease_id>"`: watches lease state transitions.
   - Set `target` for a specific state, OR set `wake_on_change: true` to snapshot the baseline on the first sample and wake on the next transition (session targets also wake on a match).
2. **`process`** — watches PID `pid` (optional `machine`, defaults to caller's machine) until exit.
3. **`file`** — watches a file `path` inside the session workspace (`action: "exists" | "mtime" | "log"`, optional RE2 `pattern` for `log`). `mtime` establishes a baseline automatically.
4. **`http`** — polls `url` (`method: "GET" | "HEAD"`, optional `status_code`, `json_pointer` + `equals_json`, or `pattern`).
5. **`command`** — runs a node-owner-defined read-only command by `command` name (optional `machine`, `exit_code`, RE2 `pattern`).
6. **`webhook`** — returns a private single-use callback URL; wakes the session when called or on `timeout_seconds` (1–604800).

## Examples

Wait for a peer session on another machine to become idle (or change state):

```json
{
  "kind": "event",
  "machine": "devbox",
  "subject": "session_id",
  "subject_id": "agy-01234567-89ab-cdef-0123-456789abcdef",
  "target": "idle",
  "timeout_seconds": 1800
}
```

Wait for a to-do to finish:

```json
{
  "kind": "event",
  "subject": "todo_id",
  "subject_id": "todo_0123456789abcdef",
  "target": "done",
  "timeout_seconds": 3600
}
```

Wait for an HTTP JSON field to become `true`:

```json
{
  "kind": "http",
  "url": "https://ci.example.com/api/runs/42",
  "method": "GET",
  "status_code": 200,
  "json_pointer": "/completed",
  "equals_json": "true",
  "timeout_seconds": 1800
}
```
