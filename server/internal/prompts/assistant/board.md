<persona-context kind="tasks-watch" rev="{{attr .Revision}}">
{{if .Base}}[Board changes since rev {{.Base}}]{{else}}[Board] Open to-dos, those whose next move is yours (next=main) first.{{end}} As of {{.At}}.{{if not .Base}} The newest board replaces every earlier one; todo_get id=<id> gives detail.{{end}}
{{range .Lines}}{{.}}
{{else}}{{if not .Base}}No open to-dos.
{{end}}{{end}}{{range .Closed}}{{.}} closed
{{end}}{{with .More}}+{{.}} more: todo_list
{{end}}</persona-context>
