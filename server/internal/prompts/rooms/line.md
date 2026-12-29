[{{if .Seq}}#{{.Seq}} {{end}}{{.At}}] {{if .Mine}}{{if .Assistant}}You{{else}}{{ctx .Name}}, your owner{{end}}{{else}}{{ctx .Name}}{{if .Assistant}}, {{ctx .Person}}'s assistant{{if .Ask}},{{end}}{{end}}{{end}}{{if .Ask}}{{if .Mine}} ask{{else}} asks{{end}}{{end}}{{if .Card}}, task “{{ctx .Title}}”: {{.State}}{{else}}:{{range .Text}}
> {{ctx .}}{{end}}{{end}}
