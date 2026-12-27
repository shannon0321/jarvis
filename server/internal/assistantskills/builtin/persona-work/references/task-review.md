# Moving a task on with `task_review`

Give the task's `todo_id` and a review verb or a `verification` list. An `accept` can include `verification` for any criteria that use structured evidence.

Judge the task by its scoped brief and its current criteria, not by handovers or the Agent's claims. See [Reviewing results](review.md) for how to check the evidence.

## Who may review

Main can accept or close any task. A supervisor Agent can rework, wait and `accept` on the tasks it supervises. Its `accept` closes an ordinary subtask of the request it supervises. Main closes everything else on the evidence it submitted: the request itself, a task that is no subtask, a subtask that declared an irreversible action or would let one that did start, and one with a decision of the owner's open. Check every criterion and include exact commit and PR references where applicable. After a specification change, read `todo_get` first. After owner input, read the worker's conversation before steering it.

The answer to a supervisor's `accept` says which it was. When the task stays open, its evidence is queued for Main even without `on_done`: end your turn. Report blockers with `report_to_supervisor`, naming the task in `todo_id`; it holds that task alone. While that review awaits Main, a question from you is refused, because an open question blocks the acceptance it asks for: report what Main should know as `progress`. Main checks the evidence and calls `task_review` with `accept: {}` to use current proofs. The closeout lists each `fresh_required` criterion and what Main's accept must carry for it: nothing within 10 minutes of the supervisor's review (and within the probe's `ttl`), a new probe after that or for an expired check. Main reports the outcome to the owner.

## accept

- `evidence` gives every current `done_when` criterion once: its `criterion` number (its one-based position, as digests and `todo_get` print them) and a `proof` (a command and its output, a link, or what you observed). Numbers read from a list that changed since are refused: read the task and review again.
- The delivery gate checks linked issues for closure. Verify any required PR, CI or deployment evidence yourself and cite the result in the relevant criterion. Leave the task open while required work remains.
- Before accepting a code task, confirm any worktree the Agent created for it has been removed once merged and clean (`git worktree remove` and `git branch -d`, never `--force` or `-D`); never force-remove dirty or unmerged work.
- `also_done`: up to 6 lines on what was done beyond the brief; the task's page lists them after the criteria.
- The conclusion card carries the task's link (its PR, or the Agent's chat). When the owner opted in at Start, an accepted task closes its idle Agent's tab; report whether it was closed, skipped or still pending, and never close the tab yourself.
- In your reply give each criterion as met, not met or dropped, then what was also done.

## Fingerprint-pinned evidence

Run the probe yourself and name its criterion by number as `criterion`, as in `accept.evidence` (`criterion_id` with the exact text also works; never both), and give the exact version of the checked subject as `subject_fingerprint`. A fingerprint can be a commit SHA, a build ID or an opaque version from the source you verified. Persona binds `verifier_id` to the authenticated reviewer. A session that worked on the task cannot verify it independently.

For a probe give `policy`, `result` (`pass` or `fail`) and `proof`. The hub records when it was checked. `ttl` is in seconds, 3600 when omitted and at most 604800. One refusal lists every problem of a call, each by criterion number. Use `cacheable` for a fixed version and `fresh_required` for dynamic or external state. Each criterion retains its latest observation and its chosen policy. Record a failing result with `verification` alone, leaving the task open.

Read `todo_get` for `criterion_evidence`: each record carries its criterion's number. When `reusable` is true and the subject still has that exact fingerprint, send just `criterion` and `subject_fingerprint` in `verification` with `accept`. Reuse keeps the original verifier, time and expiry. With `fresh_required`, run a new probe and submit its full observation with `accept`. Numbers read from a list that changed since are refused. Give `accept.evidence` for the remaining criteria that use ordinary text proofs.

## rework

- `gaps`: what the Agent must do next, one item each, concretely; `member` names the Agent (its session id) of a to-do with several.
- Persona counts the round and says its kind in the reply: input from the owner this turn is not a stalled round (`external_input`); a criterion recorded met since the previous rework restarts the stalled count (`substantive_new`); anything else is a stalled round (`repeated_error`). A third stalled round is refused, and so is any round after 10 in all. At a cap, accept the result as it is (better than bouncing low-value edge cases or style nitpicks), close it, or ask the owner if a decision is needed.
- When every Agent has stopped, Persona records the round. Send the rework with `agent_send` to resume an Agent, or use `task_plan` with the existing `todo_id` to start a replacement.

## wait

Use `wait: {"in": "30m", "summary": "Check whether the release is ready"}` to set the task's next check. The owner reads `summary` on the task's page as your conclusion of this look: one sentence in their language, what you found and what comes next. A message you send an Agent is not shown there. Set a new interval each time you need to check again. A worker's stop, fault or request for input replaces the old check.

While one of its Agents is still working, a wait that names nothing outside only sets that next check: the task stays running, never parked. Park it for something outside its Agents by naming that outside in your own words: `label` (a short tag the owner sees, a few words), `summary` (what ends the wait), and when known `actor` (who or what holds it) and `link`. For example `wait: {"in": "1d", "label": "Approval", "summary": "The database team approves the index change", "actor": "Database team", "link": "https://…"}`. A worker that goes offline or is interrupted reaches you at once whatever the task's check says; a task nothing moves (no live worker, no valid wait, no check ahead) is woken for you, and Main hears of it if it stays stuck.

When the work is done but its delivery is still out (a review, a merge, a deploy, a payment), park the task on that delivery instead of accepting it, and accept once it is delivered: the owner's list keeps it in sight. Main can park any open to-do this way, a request's own to-do included.

For a choice only Main or the Owner can make, ask directly and wait for their reply.

When the fix a task waits for is another to-do, Main names it: `wait: {"in": "2d", "after": ["<todo_id>"], "summary": "Wait for the fix"}`. This also holds a task whose supervisor Agent has an open question: the question rests, and the task is checked as soon as every named to-do closes, or at `in`.

## Owner choices

Use your runtime's native question tool for a confirmation or choice only the Owner can make. A Supervisor Agent's own question goes directly to the Owner. Use `interaction_answer` for a worker card you can resolve or `ask_escalate` to forward it to the Owner.

## close

- `outcome` `cannot`: it proved impossible; the conclusion card says why. `unwanted`: a duplicate or work no longer wanted; the task closes, its Agents are stopped and archived (`agent_archive` with `restore` brings one back) and their waiting cards end.

## Typed checks the hub runs

`todo_update` takes `checks` and `why`. Each check names a criterion by its number after the edit, using `{criterion, kind, arg}`. Use the `http` kind for a GET whose `arg` gives the URL, optional status (default 200) and body text to match. HTTP checks allow 10 seconds, 3 redirects and 64 KB and carry no credentials or headers. A check follows its criterion's exact text, so an edited or dropped criterion loses its previous check.

The hub runs the checks when the task enters pending review and records each result on the criterion as its own. A result of `cannot` (for example, when the HTTP request fails) is never met and never skipped: the criterion stays not met and its evidence says why. When all checks pass, the hub can submit the evidence for Main to review. Only Main or the owner can complete the task.

## Changing criteria with `todo_update`

A criterion is one checkable result. Put procedure and context in the assignment.

- Supply the whole `done_when` list of 1 to 6 results and a one-sentence `why`. Unchanged criteria keep their evidence. A specification edit appears on the next natural supervisor wake. Use `todo_get` to read the current specification.
- A list that adds or rewords a criterion also gives `effects`: the irreversible actions the new criteria have the task take, from the vocabulary of `task_plan`'s `effects` (`[]` for none). An effect the task has not declared (in its plan or an earlier change) is refused unless the owner's own message started the turn; once applied, the change's effects are the task's too.
- Close supervised work with `task_review` (`accept` with proofs or `close` as `cannot` or `unwanted`). Use `todo_update` state done for a completed personal or unsupervised item. A concern also needs a `report`.
