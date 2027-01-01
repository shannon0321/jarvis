Queued {{len .Tasks}} task(s) for dispatch:
{{- $shared := .Shared}}
{{range .Tasks}}- {{.Title}}{{if .Error}} on {{.Machine}}: dispatch failed: {{.Error}}{{else}} → todo {{.TodoID}} on {{.Machine}} ({{if .WaitingOn}}waiting_on: {{join .WaitingOn ", "}}{{else if .Away}}queued: {{.Away}} is offline, it goes by itself once that is back{{else}}dispatching{{end}}){{.Parent}}{{if .PreviousLaunchUnconfirmed}}. The previous launch was unconfirmed. Check the computer for a late agent. Persona will not repeat the previous launch automatically.{{end}}{{with .Catalog}}. {{len .}} catalog page{{if ne (len .) 1}}s{{end}} ({{join . ", "}}){{end}}
{{- if .Agent}} Agent {{.Agent}} {{if .Joins}}joins the Agents at work on it{{else if .WaitingOn}}takes it after that{{else if .Resumed}}is resumed for it{{else}}takes it{{end}}.
{{- else if .Follows}} Its brief points to {{.Follows}}, on the same subject.
{{- end}}
{{- if not $shared}}
{{- if eq .Supervisor "self"}} You supervise this task. Review it with task_review when notified.
{{- else if eq .Supervisor "main"}} The main conversation supervises this task and reviews it with task_review. You get a notice with its link when it ends.
{{- else if eq .Supervisor "agent"}} A supervisor Agent supervises this task.
{{- else if .Supervisor}} Leader conversation {{.Supervisor}} supervises this task and reviews it with task_review.
{{- end}}
{{- if .Pending}} The request's supervisor Agent is pending.{{end}}
{{- end}}
{{- end}}
{{end}}{{if eq $shared "pending"}}One supervisor Agent is pending for this group. You check its pieces until it starts.
{{else if eq $shared "agent"}}One Supervisor Agent checks, reworks and closes this group's pieces.
{{else if eq $shared "self"}}You check this group's pieces with task_review.
{{else if $shared}}The {{$shared}} conversation checks this group's pieces.
{{end}}{{with .MainOpen}}Main directly supervises {{.}} open piece(s).
{{end}}{{if .RulesUnread}}The owner's rules could not be read, so none went along.
{{end}}{{template "tools/dispatch_receipt" .Plan}}{{.Parents}}
