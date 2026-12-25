{{- $e := .E -}}
{{with $e.TodoReady}}{{with .PartOf}}
Part of: {{.}}{{end}}{{with .Satisfied}}
Satisfied prerequisites:{{range .}}
- "{{.Title}}" ({{.ID}}, done){{end}}{{end}}{{with .Ended}}
Prerequisites that will not finish:{{range .}}
- "{{.Title}}" ({{.ID}}, {{.State}}){{end}}
It cannot start on its own. Decide: reopen or replace what ended, start it without that, or cancel it.{{end}}{{with .Notes}}
Saved notes / launch instructions:
{{chomp (indent "  " .)}}{{end}}{{end}}{{with $e.Asks}}
Questions waiting for your decision:{{range .}}
- {{.ID}}: {{ctx .Text}}{{end}}{{end}}{{with $e.Said}}
It said:
{{chomp (indent "  " .)}}{{end}}{{with $e.Evidence}}
Its evidence:{{range .}}
- {{.}}{{end}}{{end}}{{range $e.Terminals}}
Terminal waiting for the user{{with .Machine}} on {{.}}{{end}}: {{.Title}}{{with .Hint}} ({{.}}){{end}}{{if .Waiting}}, prompting now{{end}}. Only the user types into it, in the terminal itself: {{.URL}}. Never ask anyone for that input in a message.{{end}}
