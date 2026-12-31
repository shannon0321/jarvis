The owner's standing rules changed since you were told them. {{template "shared/rule_precedence"}}
{{range .Added}}New ({{template "shared/rule_scope" .Scope}}): {{ctx .Rule}} ({{.Name}})
{{end}}{{range .Changed}}Now ({{template "shared/rule_scope" .Scope}}): {{ctx .Rule}} ({{.Name}})
{{end}}{{range .Ended}}No longer applies to you: {{ctx .}}
{{end}}
