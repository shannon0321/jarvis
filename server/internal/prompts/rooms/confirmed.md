{{if .Held}}Held for your owner: a card shows this, and it goes out when your owner presses Send. Do not wait for it.{{if .Replaced}} It replaces the card that was still waiting.{{end}}{{else}}Asked. You are told when it is over. Do not wait for it.{{end}}{{if .Away}} They cannot be reached now; it arrives when they are back.{{end}}
{{template "rooms/question" .Question}}
