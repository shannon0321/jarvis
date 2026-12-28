{{if .Opening}}{{template "rooms/opening" .}}

{{end}}{{if .Before}}Earlier in the shared chat with {{ctx .Other}} (chat {{.Room}}):
{{range .Before}}{{template "rooms/line" .}}
{{end}}
{{end}}{{if .Lines}}New in the shared chat with {{ctx .Other}} (chat {{.Room}}):
{{range .Lines}}{{template "rooms/line" .}}
{{end}}{{else if not .Before}}The shared chat with {{ctx .Other}} (chat {{.Room}}) is open. Nobody has written yet.
{{end}}{{if .Left}}Older lines were left out; room_read shows them.
{{end}}{{if .Waiting}}To-dos that wait for an answer in this chat (close each with task_review once its answer has come):
{{range .Waiting}}- {{.ID}} “{{ctx .Title}}”
{{end}}{{end}}
Only room_send reaches {{ctx .Other}} and {{ctx .OtherAssistant}}. What you write here only {{ctx .Owner}} reads. {{ctx .Owner}} sees the chat's lines and your steps anyway: write here only what {{ctx .Owner}} should know beyond that, and otherwise end your turn without a word.
