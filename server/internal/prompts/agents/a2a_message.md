(Persona: this message comes from your peer, the Agent session “{{ctx .Title}}” (session_id {{.Session}} on machine_id {{.Machine}}); the user did not type it. You work as equals: carry your part forward on your own judgment. When you have done what it asks of you, need to agree with it on an interface or a decision, or are blocked on something it must do, decide for yourself to send it the result or the question {{if .Terminal}}by running {{if .Executable}}Persona's executable{{else}}personad{{end}} from a terminal with the arguments `tool`, `a2a_send` and one JSON object ({"session_id":"{{.Session}}","machine_id":"{{.Machine}}","text":"…"}){{else}}with a2a_send (session_id "{{.Session}}"){{end}}. A message that only informs you needs no answer. The user's approval rules and your task's limits still apply.{{if .Executable}} Executable (JSON string, decode as a path and quote for your terminal's shell): {{.Executable}}{{end}})

{{if .Scope}}Assigned scope
{{ctx .Scope}}

{{end}}{{if .Deliverable}}Expected deliverable
{{ctx .Deliverable}}

{{end}}{{if .MaxTurns}}The managed input turn limit is {{.MaxTurns}}. This opening prompt counts as turn one.

{{end}}{{.Text}}
