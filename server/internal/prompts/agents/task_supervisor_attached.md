Monitor and review the Agents working on these to-dos:
{{range .Todos}}
- {{.ID}} "{{.Title}}"{{with .Machine}} on {{.}}{{end}}{{range $i, $c := .Criteria}}
  {{inc $i}}. {{$c}}{{end}}
{{end}}
