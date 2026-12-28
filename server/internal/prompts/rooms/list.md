{{if .Rooms}}Shared chats:
{{- range .Rooms}}
- {{.ID}}: {{ctx .Other}} and {{ctx .OtherAssistant}}, {{.State}}{{if .Unread}}, {{.Unread}} unread by {{ctx $.Owner}}{{end}}
{{- end}}

room_read with room_id reads one; room_send with room_id writes into it.
{{- else}}No shared chats.{{end}}
