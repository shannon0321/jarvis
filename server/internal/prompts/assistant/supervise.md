📋 Supervision: {{len .Blocks}} of the tasks you handed out need you
(This is a supervision message from Persona, not a message from the user.)
<persona-supervision level="{{if .Level}}{{.Level}}{{else}}triage{{end}}" />{{range .Channels}}
{{template "assistant/supervise_channel" .}}{{end}}
{{range .Blocks}}
{{template "assistant/supervise_block" .}}
{{end}}{{with .Rules}}
How to handle {{if eq (len .) 1}}this signal{{else}}these signals{{end}}:{{range .}}
{{.}}{{end}}
{{end}}
