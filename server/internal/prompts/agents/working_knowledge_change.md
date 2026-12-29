The owner's standing rules changed since you were told them.
{{range .Added}}New: {{ctx .Rule}} ({{.Name}})
{{end}}{{range .Changed}}Now: {{ctx .Rule}} ({{.Name}})
{{end}}{{range .Ended}}No longer holds: {{ctx .Rule}} ({{.Name}})
{{end}}
