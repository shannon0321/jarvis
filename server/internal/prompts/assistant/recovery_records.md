{{- range .}}
{{- if eq .Kind "state"}}
{{- range .Entries}}
[state | {{.Source}}] {{.Text}}{{end}}
{{- else if eq .Kind "finished"}}
{{- with .Entries}}{{range .}}
[finished work | {{.Source}}] {{.Text}}{{end}}
A follow-up goes to the Agent of finished work with task_plan and agent: its to-do ID.{{end}}
{{- else if eq .Kind "rules"}}
{{- range $i, $e := .Entries}}
{{- if and (not $i) $e.Scope}}
{{template "shared/rule_precedence"}}{{end}}
[rule | {{.Source}}{{with .Scope}} | {{template "shared/rule_scope" .}}{{end}}] {{.Text}}{{end}}
{{- else if eq .Kind "decisions"}}
{{- range $i, $e := .Entries}}
[{{if not $i}}owner decision | {{end}}{{.Source}}] {{.Text}}{{end}}
{{- else if eq .Kind "folded"}}
{{- range .Entries}}
[owner decision | closed to-dos] {{.Text}}{{end}}
{{- else if eq .Kind "quotes"}}
{{- range .Entries}}
[owner quote | {{.Source}}] {{.Text}}{{end}}
{{- else if eq .Kind "knowledge"}}
{{- with .Entries}}
Knowledge pages to re-read if needed (knowledge_read accepts entity IDs):
{{- range .}}
[knowledge | {{.Source}}] {{.Text}}{{end}}{{end}}
{{- else if eq .Kind "images"}}
{{- with .Entries}}
Pictures from recent owner turns are not carried over; these lines only index them. Ask for one again if it is still needed.
{{- range .}}
[owner image | {{.Source}}] {{.Text}}{{end}}{{end}}
{{- end}}
{{- end}}
