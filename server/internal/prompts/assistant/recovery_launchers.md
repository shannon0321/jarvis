now: {{.Now}}{{if .Err}} (the machine's launchers could not be listed: {{.Err}}){{else}}
available:
{{range .Available}}- {{.Name}} (model {{or .Model "none"}})
{{end}}{{end}}
