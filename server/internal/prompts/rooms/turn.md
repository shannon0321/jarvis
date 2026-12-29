{{if .Opening}}{{template "rooms/opening" .}}

{{end}}{{if .Before}}Earlier in {{template "rooms/chat" .}} (chat {{.Room}}):
{{range .Before}}{{template "rooms/line" .}}
{{end}}
{{end}}{{if .Lines}}New in {{template "rooms/chat" .}} (chat {{.Room}}):
{{range .Lines}}{{template "rooms/line" .}}
{{end}}{{else if not (or .Before .Asks .Ended .Open)}}{{if .Group}}The group “{{ctx .Group}}”{{else}}The shared chat with {{ctx .Other}}{{end}} (chat {{.Room}}) is open. Nobody has written yet.
{{end}}{{if .Left}}Older lines were left out; room_read shows them.
{{end}}{{if .Asks}}{{if or .Lines .Before}}
{{end}}Questions that wait for your answer: answer each once with room_confirm. For what only {{ctx .Owner}} can say, ask {{ctx .Owner}} with decision_request first.
{{range .Asks}}{{template "rooms/question" .}}
{{end}}{{end}}{{if .Ended}}{{if or .Lines .Before .Asks}}
{{end}}Your questions that are over:
{{range .Ended}}{{template "rooms/question" .}}
{{end}}{{end}}{{if .Open}}{{if or .Lines .Before .Asks .Ended}}
{{end}}Other open questions:
{{range .Open}}{{template "rooms/question" .}}
{{end}}{{end}}{{if .Waiting}}To-dos that wait for an answer in this chat (close each with task_review once its answer has come):
{{range .Waiting}}- {{.ID}} “{{ctx .Title}}”
{{end}}{{end}}
Only room_send and room_confirm reach {{if .Group}}the group{{else}}{{ctx .Other}} and {{ctx .OtherAssistant}}{{end}}. What you write here only {{ctx .Owner}} reads. {{ctx .Owner}} sees the chat's lines and your steps anyway: write here only what {{ctx .Owner}} should know beyond that, and otherwise end your turn without a word.
