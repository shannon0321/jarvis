{{if .Before}}The lines before it, oldest first:
{{range .Before}}{{template "rooms/line" .}}
{{end}}
{{end}}{{ctx .Owner}}'s new line:{{range .Text}}
> {{ctx .}}{{end}}
