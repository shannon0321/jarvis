Pull or merge request {{ctx .URL}}, delivered by this accepted to-do, now reports: {{ctx .State}}
{{- with .Review}}; review {{ctx .}}{{end}}
{{- with .Checks}}; checks {{ctx .}}{{end}}
{{- with .Head}}; head {{ctx .}}{{end}}.
{{- if or (eq .State "merged") (eq .State "closed")}} Persona stops watching it.{{end}}
