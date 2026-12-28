[{{if .Seq}}#{{.Seq}} {{end}}{{.At}}] {{if .Mine}}{{if .Assistant}}You{{else}}{{ctx .Name}}, your owner{{end}}{{else}}{{ctx .Name}}{{if .Assistant}}, {{ctx .Person}}'s assistant{{end}}{{end}}{{if .Card}}, task “{{ctx .Title}}”: {{.State}}{{else}}{{if .Waiting}} (held: your owner has not sent it yet){{end}}:{{range .Text}}
> {{ctx .}}{{end}}{{end}}
