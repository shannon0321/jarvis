# Session rows

`spec/fixtures/session-rows/queries.json` pins how a `/api/v1/sessions` query selects, orders and counts rows. The hub pushes each row with the facts its index reads (`server/internal/sessionlist/facts.go`), and the web app answers the same queries from them (`web/src/lib/rows/session-query.ts`).

- `rows`: made-up sessions, each `machine_id`, `session_id`, `updated_at` and its facts `f`.
- `queries`: a query string, the ids it selects in order (the `["<machine>","<session>"]` tuples), and its counts.

The index writes the file, the web app reads it. After an intended change of the query's meaning, regenerate it with `UPDATE_GOLDEN=1 go test ./internal/sessionlist -run '^TestFactsSelectWhatTheIndexSelects$'`. A text search (`q`, `search`) is not in it: the hub answers those.
