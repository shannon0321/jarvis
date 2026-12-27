{{if .Closed}}Task {{.ID}} is accepted and closed. Persona handles completion notices. Do not repeat the result. For outstanding owner sign-off, ask Main on the open parent via report_to_supervisor(kind="question").
{{- else}}Task {{.ID}} {{if .Again}}was already verified and is{{else}}verified and{{end}} still open. Persona queues your evidence for Main, which closes this one
{{- with .Effects}}: it declared {{join . ", "}}{{end}}{{with .Releases}}: once closed, {{join . ", "}} may start, which takes an irreversible action{{end}}{{if .Unread}}: its plan could not be read{{end}}{{if .Owner}}: the owner decides or checks something about it{{end}}. End your turn. Never repeat the result to Main with report_to_supervisor or a2a_send.
{{- end}}
