{{- if eq .Outcome "cancelled"}}Cancelled, not done{{with .Reason}}: {{.}}{{end}}{{with .TodoID}}; todo_get(id="{{.}}"){{end}}
{{- else if eq .Outcome "cannot"}}Closed as cannot be done{{with .Reason}}: {{.}}{{end}}{{with .TodoID}}; todo_get(id="{{.}}"){{end}}
{{- else}}Accepted by {{if eq .By "hub"}}the hub{{else if eq .By "rollup"}}roll-up{{else}}its supervisor Agent{{with .Agent}} {{.}}{{end}}{{end}}{{with .PR}}; PR {{.}}{{with $.PRState}} ({{.}}){{end}}{{end}}{{with .Reason}}; {{.}}{{end}}{{with .TodoID}}; todo_get(id="{{.}}"){{end}}{{range .Pieces}}
- piece “{{.Title}}”: {{.Verdict}}{{end}}{{end}}
