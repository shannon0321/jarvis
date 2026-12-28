{{if or .Todo .PreviousID}}(Persona: {{if .Todo}}continue task {{.Todo}}, "{{ctx .Title}}".{{if .Lead}} Read it with todo_get before working. Its record holds the scope, review history, evidence and decisions.{{end}} Use the same task ID in reports.{{with .Brief}} The brief is {{.}}.{{end}}{{else}}the Agent that knows this cannot go on with it.{{with .Earlier}} This is the record of its earlier task {{.}} “{{ctx $.Title}}”.{{end}}{{end}}

{{with .Notes}}Recorded task notes:
{{ctx .}}

{{end}}{{with .Criteria}}Recorded criteria:{{range .}}
- {{ctx .}}{{end}}

{{end}}Previous Agent{{with .Previous}} "{{ctx .}}"{{end}} (session {{.PreviousID}}).{{if not .Lead}} Read what it did and decided with a2a_read before you go on.{{end}}{{with .LastReply}} Its last reply was:

{{ctx .}}{{end}})

{{end}}{{with .Worktree}}(Persona: this Agent starts in the main checkout. The requested working checkout is {{ctx .}}. Check whether it still exists and inspect its changes before editing.)

{{end}}{{with .Follows}}(Persona: {{.}} “{{ctx $.FollowsTitle}}” was about the same subject.{{with $.FollowsAgent}} If this builds on it, first read with a2a_read what its Agent did (session {{.}}).{{end}})

{{end}}{{.Text}}
