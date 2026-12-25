All {{len .Children}} part_of child to-dos are now done.
   Completed children:{{range .Children}}
   - "{{.Title}}" ({{.ID}}{{with .PRs}}; PRs: {{join . ", "}}{{end}}{{with .Held}}; delivery: {{.}}{{end}}){{end}}{{with .Notes}}
   Parent notes:
{{chomp (indent "   " .)}}{{end}}
   Check the parent's own criteria. Accept supervised work with task_review and evidence for each criterion, or finish an unsupervised grouping item with todo_update state done. Summarize the result for the owner. Plan any missing work.{{if .Held}}
   A child's delivery is short of live: until it is delivered, park the parent with task_review wait (label, summary, link) instead of closing it.{{end}}{{if .Concern}}
   This parent is a concern: tell the owner the outcome and record it with todo_update state done and a report.{{end}}
