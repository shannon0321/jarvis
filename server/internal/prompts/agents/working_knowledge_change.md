The owner's standing rules changed since you were told them.
{{range .Added}}New ({{template "shared/rule_scope" .Scope}}): {{ctx .Rule}} ({{.Name}})
{{end}}{{range .Changed}}Now ({{template "shared/rule_scope" .Scope}}): {{ctx .Rule}} ({{.Name}})
{{end}}{{range .Ended}}No longer holds: {{ctx .Rule}} ({{.Name}})
{{end}}
