{{with .Stage}}stage={{.}} · {{end}}{{with .State}}state={{.}} · {{end}}{{if .OwnerWait}}waiting=owner · {{else if .Escalated}}waiting=escalation · {{end}}todo_get id={{.ID}}{{range .Questions}}
open question: {{.}}{{end}}{{with .Report}}
last report: {{.}}{{end}}{{with .Check}}
next_check: {{.}}{{with $.CheckNote}} · {{.}}{{end}}{{end}}{{if or .Agents .MoreAgents}}
agents: {{join .Agents ", "}}{{if .MoreAgents}} +{{.MoreAgents}}{{end}}{{end}}{{with .Title}}
title: {{.}}{{end}}{{if .Criteria}}
done_when ({{.Criteria}}{{with .Met}}, {{.}} met{{end}}{{with .NotMet}}, {{.}} not_met{{end}}){{if .DoneWhen}}: {{join .DoneWhen "; "}}{{if .MoreCriteria}} +{{.MoreCriteria}}{{end}}{{end}}{{end}}{{with .Background}}
background: {{.}}{{end}}
