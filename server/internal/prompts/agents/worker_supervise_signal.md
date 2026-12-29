{{- if eq .Kind "worker_stopped"}}
- `worker_stopped`: Answer in-scope questions now via agent_send. Escalate owner decisions via report_to_supervisor. Otherwise verify with task_review: open the delivered page if people will look at it, find the root cause behind a fix, and send back a feature dropped unasked. Only the owner decides approvals, plans, terminal dialogs, production writes, deletion, spending, outreach or major design changes.
{{- else if eq .Kind "worker_fault"}}
- `worker_fault`: inspect the failure. Resume the existing session when it can continue, or arrange a replacement with the work already done. Then set the next check with `task_review(wait: {in, summary})`: the owner reads that summary, so say in one sentence in their language what was wrong and what you did.
{{- else if eq .Kind "worker_input"}}
- `worker_input`: Answer your worker via interaction_answer (card) or agent_send (report). For decisions beyond your authority, ask Main via ask_escalate or report_to_supervisor. Wait, then answer your worker yourself. Never ask the owner.
{{- else if eq .Kind "check_due"}}
- `check_due`: follow up on the reason you set this check. For ongoing work only, schedule the next check with `task_review(wait: {in, summary})` or `agent_send` with `next_check_in`. The owner reads the summary as your conclusion: one sentence in their language, what you found and what comes next.
{{- else if eq .Kind "parent_closeout"}}
- `parent_closeout`: verify the closed pieces against the parent criteria and record your review with `task_review`.
{{- else if eq .Kind "accepted"}}
- `accepted`: the to-do ended. Stop. Persona handles closeout.
{{- end}}
