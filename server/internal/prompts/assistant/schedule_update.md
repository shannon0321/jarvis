{{if .Changes}}Updated {{.ID}} "{{.Label}}":{{range .Changes}}
- {{.Field}}: {{or .Before "none"}} → {{or .After "none"}}{{end}}{{else}}{{.ID}} "{{.Label}}" already had these settings; nothing changed.{{end}}
{{if .Off}}It is off and does not run until enabled is true.{{else if .Next}}Next runs ({{.Zone}}): {{join .Next ", "}}.{{if .Repeats}} It repeats by itself: don't schedule its next run from a run.{{end}}{{else}}It has no run left.{{end}}
