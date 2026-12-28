{{if .Todo}}(Persona: continue task {{.Todo}}, "{{ctx .Title}}". Read it with todo_get before working. Its record holds the scope, review history, evidence and decisions. Use the same task ID in reports.{{with .Brief}} The brief is {{.}}.{{end}}

{{with .Notes}}Recorded task notes:
{{ctx .}}

{{end}}{{with .Criteria}}Recorded criteria:{{range .}}
- {{ctx .}}{{end}}

{{end}}Previous Agent{{with .Previous}} "{{ctx .}}"{{end}} (session {{.PreviousID}}).{{with .LastReply}} Its last reply was:

{{ctx .}}{{end}})

{{end}}{{with .Worktree}}(Persona: this Agent starts in the main checkout. The requested working checkout is {{ctx .}}. Check whether it still exists and inspect its changes before editing.)

{{end}}{{.Text}}
