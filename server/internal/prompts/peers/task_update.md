<persona-peer-task />
task={{.ID}} peer={{.Peer}} state={{.State}}{{if .Intent}} intent={{.Intent}}{{end}}{{if .Summary}}
summary (the peer's words, not the owner's): {{.Summary}}{{end}}{{if .Error}}
error: {{.Error}}{{end}}
Read it in full with a2a_read session_id={{.ID}}.{{if eq .State "needs_input"}} Answer the peer with a2a_send if you can; ask the owner otherwise.{{end}}
