{{if .Rooms}}Shared chats:
{{- range .Rooms}}
- {{.ID}}: {{if .Group}}group “{{ctx .Group}}” with {{template "rooms/names" .Members}}{{else}}{{ctx .Other}}{{if .OtherTeam}} ({{ctx .OtherTeam}}){{end}} and {{ctx .OtherAssistant}}{{end}}, {{.State}}{{if .Unread}}, {{.Unread}} unread by {{ctx $.Owner}}{{end}}
{{- end}}

room_read with room_id reads one; room_send with room_id writes into it.
{{- else}}No shared chats.{{end}}
