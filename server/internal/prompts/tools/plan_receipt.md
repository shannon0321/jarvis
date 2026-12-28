Queued {{len .Tasks}} task(s) for dispatch:
{{- $agent := false}}
{{range .Tasks}}- {{.Title}}{{if .Error}} on {{.Machine}}: dispatch failed: {{.Error}}{{else}} → todo {{.TodoID}} on {{.Machine}} ({{if .WaitingOn}}waiting_on: {{join .WaitingOn ", "}}{{else if .Away}}queued: {{.Away}} is offline, it goes by itself once that is back{{else}}dispatching{{end}}){{.Parent}}{{with .Phase}} [phase {{.}}]{{end}}{{with .Unenforced}} (not held by capability: {{join . ", "}}){{end}}{{if .PreviousLaunchUnconfirmed}}. The previous launch was unconfirmed. Check the computer for a late agent. Persona will not repeat the previous launch automatically.{{end}}{{with .Rules}}. {{.}}{{end}}
{{- if .Agent}} Agent {{.Agent}} {{if .Joins}}joins the Agents at work on it{{else if .WaitingOn}}takes it after that{{else if .Resumed}}is resumed for it{{else}}takes it{{end}}.
{{- else if .Follows}} Its brief points to {{.Follows}}, on the same subject.
{{- end}}
{{- if eq .Supervisor "self"}} You supervise this task. Review it with task_review when notified.
{{- else if eq .Supervisor "main"}} The main conversation supervises this task and reviews it with task_review. You get a notice with its link when it ends.
{{- else if eq .Supervisor "agent"}} A supervisor Agent supervises this task.{{ $agent = true }}
{{- else if .Supervisor}} Leader conversation {{.Supervisor}} supervises this task and reviews it with task_review.
{{- end}}
{{- if .Pending}} The request's supervisor Agent is pending.{{ $agent = true }}{{end}}
{{- if .Unasked}} A supervisor Agent was chosen automatically for the request due to its open subtasks. The user was told. Use todo_update with supervisor "main" to take it back.{{end}}
{{- end}}
{{end}}{{template "tools/dispatch_receipt" .Plan}}
{{- if $agent}} A supervisor Agent checks and closes ordinary subtasks assigned to it. You close the request and subtasks that declared an irreversible action or wait for the user.{{end}}{{.Parents}}
