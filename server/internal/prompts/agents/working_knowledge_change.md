The owner's standing rules changed since you were told them.
{{range .Added}}New: {{ctx .Rule}} ({{.Name}})
{{end}}{{range .Changed}}Now: {{ctx .Rule}} ({{.Name}})
{{end}}{{range .Ended}}No longer holds: {{ctx .Rule}} ({{.Name}})
{{end}}{{with .Left}}{{.}} more did not fit here; knowledge_search finds them.
{{end}}
