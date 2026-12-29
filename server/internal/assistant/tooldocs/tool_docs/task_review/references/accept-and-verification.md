---
summary: Accepting tasks with criterion evidence, supervisor-to-Main closeout handoff, and fingerprint-pinned verification probes.
---

# `task_review`: `accept` and fingerprint-pinned `verification`

## `accept`

- Supply `accept.evidence` covering every current `done_when` criterion once: 1-based `criterion` index (as shown by `todo_get`) and concrete `proof` (command + output, commit SHA, PR URL, or live observation).
- `accept.also_done`: up to 6 lines summarizing verified extra work beyond the brief.
- **Delivery gate**: Persona checks linked issues for closure; independently verify required PR, CI, and live deployment evidence before accepting.
- **Worktrees**: confirm any git worktree created for the task is cleanly removed (`git worktree remove` and `git branch -d`, never `--force` or `-D`) once merged.
- **Supervisor vs Main accept**:
  - Accepting an ordinary subtask closes it. Main gets one completion notice for `on_done: "wake"` or when only waiting siblings remain. Parallel work stays quiet. When all pieces finish, the parent stays open. Its supervisor or Main receives a review request and decides whether to dispatch more work or submit the result.
  - If the result leaves the parent waiting for an owner decision or sign-off, first send Main the question, options and recommendation via `report_to_supervisor(kind="question", todo_id=<parent>)`. Use `blocked` for an action and `ask_escalate` for an existing card. Accept only independently complete work. Leave the affected task open for the answer.
  - For root goals, non-subtasks, subtasks declaring irreversible `effects` (or unblocking one), or tasks with an open owner decision, the Supervisor's `accept` keeps the task open and queues its evidence for Main — end your turn and do not open a question while Main reviews (use `report_to_supervisor(progress)` if extra context is needed).
  - Main checks the submitted proofs and calls `task_review` with `accept: {}` to reuse current valid proofs (and supplies fresh probes only for expired `fresh_required` criteria; within 10 minutes of the supervisor's check and within `ttl`, no re-probe is required).
- **Tab closing**: when the owner opted in, acceptance closes idle Agent tabs automatically; report whether closed, skipped, or pending, and never close tabs manually.

## Fingerprint-pinned `verification`

Use `verification` (alone to record a probe while leaving the task open, or alongside `accept`) to bind evidence to the exact checked subject:

- Identify the criterion by 1-based `criterion` OR exact text `criterion_id` (never both).
- `subject_fingerprint` (required): exact commit SHA, build ID, or opaque version of what you checked. Persona binds `verifier_id` to the authenticated reviewer; a session that worked on the task cannot independently verify it.
- For a new probe, include `policy` (`"cacheable"` for immutable versions or `"fresh_required"` for live/external state), `result` (`"pass"` or `"fail"`), `proof`, and optional `ttl` (seconds; default 3600, max 604800).
- **Reusing cached verification**: read `criterion_evidence` from `todo_get`. When `reusable` is `true` and the subject still has the exact same fingerprint, pass only `criterion` and `subject_fingerprint` in `verification` with `accept`. For `fresh_required`, always run a fresh probe and submit its full observation.
- Supply `accept.evidence` for any remaining criteria that use plain text proofs.

## Example

```json
{
  "todo_id": "todo_0123456789abcdef",
  "accept": {
    "evidence": [
      {"criterion": 2, "proof": "Worktree removed cleanly; git worktree list shows main only"}
    ],
    "also_done": ["Updated unit test fixture for edge case"]
  },
  "verification": [
    {
      "criterion": 1,
      "subject_fingerprint": "a1b2c3d4e5f67890",
      "policy": "cacheable",
      "result": "pass",
      "proof": "go test -race -count=1 ./internal/auth -> PASS (0.42s)"
    }
  ]
}
```
