Queued {{len .Tasks}} task(s) for dispatch:
{{range .Tasks}}- {{.Title}}{{if .Error}} on {{.Machine}}: dispatch failed: {{.Error}}{{else}} → todo {{.TodoID}} on {{.Machine}} ({{with .Queued}}queued: {{.}}{{else}}{{with .WaitingOn}}waiting_on: {{join . ", "}}{{else}}dispatching{{end}}{{end}}){{.Parent}}{{with .Phase}} [phase {{.}}]{{end}}{{with .Unenforced}} (not held by capability: {{join . ", "}}){{end}}{{if .PreviousLaunchUnconfirmed}}. The previous launch was unconfirmed. Check the computer for a late agent. Persona will not repeat the previous launch automatically.{{end}}{{with .Rules}}. {{.}}{{end}}{{end}}
{{end}}{{template "tools/dispatch_receipt" .Plan}}
{{- if eq .Supervisor "self"}} You supervise them: a supervision message comes when one needs you (review it with task_review).
{{- else if eq .Supervisor "main"}} The main conversation supervises them (its supervision messages and task_review); this conversation gets a one-line notice with the task's link when each one ends.
{{- else if eq .Supervisor "agent"}} {{if .Unasked}}So many subtasks of the request are open that a supervisor Agent now supervises them (the user was told; todo_update supervisor: "main" takes it back){{else}}A supervisor Agent supervises them{{end}}. It checks the work and closes ordinary subtasks. You close the request, and subtasks that declared an irreversible action or wait for the user.
{{- else if .Supervisor}} Leader conversation {{.Supervisor}} supervises them: their supervision messages go there, and it reviews them with task_review.
{{- end}}{{.Duplicates}}{{.Parents}}
