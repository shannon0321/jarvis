{{.ID}} "{{.Title}}"{{with .Machine}} on {{.}}{{end}}: {{if eq .State "not_started"}}its Agent did not start
{{- else if eq .State "planned"}}no Agent works on it yet
{{- else if eq .State "delivered"}}delivered{{with .Since}} {{.}}{{end}}, not verified yet
{{- else if eq .State "reported"}}its Agent reported{{with .Since}} {{.}}{{end}}: {{.On}}
{{- else if eq .State "stopped"}}its Agent stopped{{with .On}}: {{.}}{{end}}
{{- else if eq .State "rework"}}sent back (round {{.Round}}), not delivered again yet
{{- else if eq .State "parked"}}waits until {{.Check}}{{with .On}} for {{.}}{{end}}
{{- else if eq .State "verified"}}verified{{with .Since}} {{.}}{{end}}, waits for Main to close it
{{- else}}at work
{{- end}}{{if and .Check (ne .State "parked")}}, next check {{.Check}}{{end}}{{with .Asks}}, {{.}} unanswered question{{if ne . 1}}s{{end}} of its Agent{{end}}{{with .Asked}}, its supervisor asked Main: {{.}}{{end}}
