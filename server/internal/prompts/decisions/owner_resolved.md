<persona-decision />
{{range .Items}}{{.ID}}: {{.Action}}{{if .Custom}} (owner custom decision){{end}}
{{end}}Owner resolved: call decision_get, act, then decision_complete.
