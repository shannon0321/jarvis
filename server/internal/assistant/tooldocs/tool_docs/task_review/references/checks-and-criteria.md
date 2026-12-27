---
summary: Editing done_when criteria and attaching hub-run HTTP checks via todo_update during supervision.
---

# `task_review`: working with `todo_update` criteria and typed checks

## Changing `done_when` criteria (`todo_update`)

- Pass the entire `done_when` list (1–6 checkable outcomes, <=300 chars each) and a one-sentence `why` in the owner's language. Unchanged criteria keep their recorded evidence.
- When adding or rewording criteria, include `effects` for any new irreversible actions introduced (`[]` for none). New undeclared effects are refused unless the owner's own message started the turn.
- A specification edit reaches a Supervisor Agent on its next natural wake; read `todo_get` before calling `task_review`.

## Hub-run typed checks (`todo_update` `checks`)

- Attach deterministic hub checks using `checks` + `why`. Each entry names a 1-based `criterion` after the edit, `kind`, and `arg`.
- Supported kind: `http` — performs an HTTP GET (10s timeout, up to 3 redirects, 64 KB limit, no credentials or custom headers). `arg` specifies the URL plus optional expected status (default 200) and body match text.
- Checks track exact criterion text; editing or dropping a criterion clears its old check.
- When the task enters pending review, the hub executes the checks and records results on each criterion. A failing or errored check (`cannot`) stays `not_met` with its failure reason and is never silently skipped.
