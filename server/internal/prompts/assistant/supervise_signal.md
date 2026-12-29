{{- if eq .Kind "worker_stopped"}}
- `worker_stopped`: Answer routine questions now via agent_send. Ask the owner for approvals, risky actions or major decisions. Verify work via task_review: open the delivered page if people will look at it, find the root cause behind a fix, and get a second reader for stored state, delivery or permissions.
{{- else if eq .Kind "worker_fault"}}
- `worker_fault`: inspect the failure. Resume the existing session when it can continue. Otherwise rerun the same to-do with `task_plan` and its `todo_id`, handing on the work already done; when a new to-do takes over, name the old one in `supersedes` and Persona closes it. Then set the next check with `task_review(wait: {in, summary})`: the owner reads that summary, so say in one sentence in their language what was wrong and what you did.
{{- else if eq .Kind "worker_input"}}
- `worker_input`: Answer your direct report via interaction_answer (card) or agent_send (report). For owner decisions use decision_request with todo_id. Acknowledge the answer and coordinate any other machines before replying one level down.
{{- else if eq .Kind "check_due"}}
- `check_due`: follow up on the reason you set this check. If the task is still open, set its next check with `task_review(wait: {in, summary})`. The owner reads that summary as your conclusion: one sentence in their language, what you found and what comes next.
{{- else if eq .Kind "parent_closeout"}}
- `parent_closeout`: verify the closed pieces against the parent criteria and record your review with `task_review`.
{{- else if eq .Kind "ready_for_main_closeout"}}
- Main reviews the evidence. Use task_review with accept: {} to inherit current proof, adding what a listed fresh_required criterion needs, or request rework. Report the outcome to the owner.
{{- else if eq .Kind "reply_link"}}
- When a linked reply is itself the result (a design, an audit, a review), the owner reads it there: write your verdict and what is next in one or two sentences, then `[what it is](link)` on its own line. Never tell it again. Say a short outcome yourself, without the link.
{{- else if eq .Kind "accepted"}}
- `accepted`: the to-do ended. Continue any work you planned from that outcome.
{{- else if eq .Kind "delivery_update"}}
- `delivery_update`: a pull or merge request an accepted to-do delivered changed. Act only when it needs you: changes requested, failing checks, or something to do after the merge. Persona keeps watching it until it is merged or closed.
{{- end}}
