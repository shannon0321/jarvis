All {{len .Children}} part_of child to-dos have finished. The parent stays open for your decision.
   Completed children:{{range .Children}}
   - "{{.Title}}" ({{.ID}}{{if .Cancelled}}, cancelled{{end}}{{with .PRs}}; PRs: {{join . ", "}}{{end}}{{with .Held}}; delivery: {{.}}{{end}}){{end}}{{with .Notes}}
   Parent notes:
{{chomp (indent "   " .)}}{{end}}
   Check the whole goal. If work remains, dispatch the next phase within your scope or ask Main to plan it. Otherwise use task_review with evidence. A supervisor submits a root goal to Main for final acceptance. Main can finish an unsupervised grouping item with todo_update state done.{{if .Held}}
   A child's delivery is short of live: until it is delivered, park the parent with task_review wait (label, summary, link) instead of closing it.{{end}}{{if .Concern}}
   This parent is a concern: tell the owner the outcome and record it with todo_update state done and a report.{{end}}
