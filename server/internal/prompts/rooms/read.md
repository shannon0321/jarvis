Chat {{.Room}} with {{ctx .Other}} and {{ctx .Other}}'s assistant {{ctx .OtherAssistant}}: {{.State}}.
{{- if .Cards}}

Task cards:
{{- range .Cards}}
- {{template "rooms/line" .}}
{{- end}}
{{- end}}
{{- if .Lines}}

Lines, oldest first:
{{- if .Left}}
(older lines were left out; room_read with after 1 reads from the start)
{{- end}}
{{- range .Lines}}
{{template "rooms/line" .}}
{{- end}}
{{- else}}

No lines{{if .After}} after #{{.After}}{{end}}.
{{- end}}
{{- if .More}}

More lines follow: call room_read with after {{.Next}}.
{{- end}}
