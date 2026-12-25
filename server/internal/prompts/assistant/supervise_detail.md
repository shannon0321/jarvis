{{- $e := .E -}}
{{with $e.TodoReady}}{{with .PartOf}}
Parent request: {{.}}{{end}}{{with .Satisfied}}
Satisfied prerequisites:{{range .}}
- {{.Title}} ({{.ID}}, done){{end}}{{end}}{{with .Ended}}
Prerequisites that will not finish:{{range .}}
- {{.Title}} ({{.ID}}, {{.State}}){{end}}
It cannot start on its own. Decide: reopen or replace what ended, start it without that, or cancel it.{{end}}{{with .Notes}}
To-do notes / launch instructions:
{{chomp (indent "  " .)}}{{end}}{{end}}{{with $e.Asked}}
Original request ({{$e.AskedAt}}, the user's own words): {{.}}{{end}}{{with $e.Started}}
Why this exists (the user did not ask for it directly): started by {{if eq . "routine"}}a routine{{else if eq . "hub"}}Persona itself{{else}}the assistant{{end}}{{with $e.StartedWhy}}; reason: {{.}}{{end}}{{end}}{{with $e.Inbox}}
Inbox event {{.Item}} “{{.Title}}”{{with .Sender}}, newest message sent by {{.}}{{end}}{{with .Preview}}: “{{.}}”{{end}}{{with .URL}} ({{.}}){{end}}{{if .AfterAcceptance}}. The to-do was accepted but the PR is not closed yet. Read this feedback and keep the original acceptance record{{end}}{{if eq .ToAgent "sent"}}; the hub already sent the gist and the link straight to its Agent (it received them); this is a copy{{end}}{{end}}{{with $e.Recommend}}
{{if eq $e.Kind "decide"}}Its supervisor Agent recommends{{else}}Recommended{{end}}: {{.}}{{end}}{{range $e.Asks}}
- Card interaction_id={{.ID}} (machine={{.Machine}}, {{if eq .Kind "permission"}}permission{{else if eq .Kind "plan"}}plan{{else if eq .Kind "screen"}}terminal choice, only the user can act; use ask_escalate when the user needs to choose{{else}}question{{end}}, session_id={{.Session}}{{if .Reminded}}, not handled in time; the user turned on push grading, so it was not sent to the user and is handed to you once more{{else if .Raised}}, the next level did not handle it in time and it was raised to you{{end}}):
{{chomp (indent "  " .Text)}}{{end}}{{with $e.Decisions}}
Already settled for this task:
{{chomp (indent "  " .)}}{{end}}{{with $e.Ask}}
It is asking:
{{chomp (indent "  " .)}}{{end}}{{with $e.Said}}
It said:
{{chomp (indent "  " .)}}{{end}}{{with $e.Standings}}
Where each stands:{{range .}}
- {{template "shared/standing" .}}{{end}}{{end}}{{with $e.Evidence}}
Evidence it gave:{{range .}}
- {{.}}{{end}}{{end}}{{if not $e.Last}}{{with $e.LastLink}}
Its worker's last reply: {{.}}{{end}}{{end}}{{with $e.Fresh}}
fresh_required criteria, what your accept must carry:{{range .}}
- criterion {{.N}}: {{if .Minutes}}nothing for {{.Minutes}} more minute{{if ne .Minutes 1}}s{{end}}, which take the supervisor's probe over; after that, a new probe in verification{{else}}a new probe in verification{{end}}{{end}}{{end}}{{with $e.Files}}
Files it handed back (already on your computer; read them directly, do not ask it to paste the content):{{range .}}
- {{.Name}}{{if .Error}} (not retrieved: {{.Error}}; on the original computer at {{.Path}}){{else}}: {{.Path}}{{end}}{{end}}{{end}}{{with $e.Review}}
Independent review (the reviewer saw only the task requirements and the change, not the Agent's reasoning): {{if eq .State "failed"}}the review did not complete ({{.Error}}){{else if eq .State "clean"}}no blocking issues{{with .Count}}, {{.}} non-blocking findings{{end}}{{else}}the rework rounds are used up, with {{.Blocking}} blocking issues left{{end}}{{with .Findings}}
{{chomp (indent "  " .)}}{{end}}{{end}}{{range $e.Terminals}}
Terminal waiting for the user{{with .Machine}} on {{.}}{{end}}: {{.Title}}{{with .Hint}} ({{.}}){{end}}{{if .Waiting}}, prompting now{{end}}. Only the user types into it, in the terminal itself (the main conversation shows them an Open terminal button); when you tell them, give this link and never ask for the input in chat: {{.URL}}{{end}}
