{{.N}}. {{if and (eq .Role "leader") (not .Own)}}Worker to-do{{else}}Task{{end}} “{{.Title}}” ({{.ID}}, {{if .Multi}}signals={{join .Kinds ", "}}{{else}}signal={{index .Kinds 0}}{{end}}{{with .Link}}, link {{.}}{{end}}){{if .Gone}}: it was {{.Gone}} since this signal was raised; nothing is left to do for it{{else}}{{if .Multi}}{{range .Signals}}
   - {{.Kind}}{{with .What}}: {{.}}{{end}}{{if .Detail}}
{{chomp (indent "     " .Detail)}}{{end}}{{end}}{{else}}{{range .Signals}}{{with .What}}: {{.}}{{end}}{{if .Detail}}
{{chomp (indent "   " .Detail)}}{{end}}{{end}}{{end}}{{with .SpecChange}}
   Specification updated (rev {{.Seen}} → {{.Current}}): Main updated this to-do's goal, background or acceptance criteria since your last check. Call todo_get(id="{{.TodoID}}") first to read the current specification and align your review to it.
{{- end}}{{with .Facts}}
   spec_rev={{.Revision}}. Reports require independent checks. Recheck missing, conflicting, expired or live evidence.{{range .Lines}}{{if not .Unchanged}}
   #{{.Number}} [{{.State}}] source={{ctx (or .Source "ledger")}}{{if .Verifier}} observation={{.Result}} subject_fingerprint={{printf "%q" .Fingerprint | ctx}} verifier={{ctx .Verifier}} policy={{.Policy}} at={{.VerifiedAt}} ttl={{.TTL}} expired={{.Expired}}{{end}}{{with .Text}} · {{ctx .}}{{end}}{{with .Evidence}}
      {{ctx .}}{{end}}{{end}}{{end}}{{if .HasMissing}}
   Needs verification:{{range .Lines}}{{if .Missing}} #{{.Number}}{{end}}{{end}}{{end}}{{end}}{{if .ShowCriteria}}
   {{if eq .Role "leader"}}Review criteria{{else}}Acceptance criteria{{end}}:{{range .Criteria}}
   {{.N}}. [{{.State}}] {{.Text}}{{with .Evidence}} — {{.}}{{end}}{{with .By}} (by {{.}}){{end}}{{end}}{{if .NoCriteria}} {{if eq .Role "leader"}}not written down: judge by what the task asked for{{else}}not recorded{{end}}{{end}}{{end}}{{range $w := .Words}}{{if .Text}}
   {{if eq $.Role "leader"}}Its last reply{{else}}What the Agent said last{{end}}{{if .Whole}} (whole{{if .Link}}, {{.Link}}{{else if gt (len $.Words) 1}}{{with .Session}}, session {{.}}{{end}}{{end}}){{else}}{{with .Session}} (a part{{with $w.Link}}, {{.}}{{end}}, agent_read{{if eq $.Role "leader"}} todo_id={{$.ID}}{{end}} session_id={{.}} mode=final_reply full=true has all of it){{end}}{{end}}:
{{chomp (indent "   " .Text)}}{{end}}{{end}}{{end}}
