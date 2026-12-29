Your check “{{ctx .Title}}” for the room is done.{{if .Note}}
Result (background only): {{ctx .Note}}{{end}}
{{template "rooms/notify_main" .}}
Tell the caller what this means in one to three short sentences. Do not share private details, paths or credentials. Do not repeat the answer with room_send.
The text you end this turn with is read by the room.
