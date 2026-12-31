{{.Key}}{{if .Title}} ({{.Title}}){{end}}
About: {{.About}}
Actions: {{.Actions}}{{if .Value}}
Value: {{.Value}}{{end}}{{if .Schema}}
Schema: {{.Schema}}{{end}}
{{template "shared/settings_approval" .}}
Risk: {{.Risk}}: {{if eq .Risk "self"}}it can stop this main conversation. Persona checks it live before saving it, keeps the change on probation until the next main turn succeeds, and goes back to the last known good model, launcher and computer when that turn fails{{else if eq .Risk "secret"}}the owner types the secret on a protected card; never ask for it, repeat it or send it in chat{{else if eq .Risk "sensitive"}}follow the approval policy for this turn{{else}}it applies at once and answers with before → after{{end}}.
Applies: {{if .Applies}}{{.Applies}}{{else}}once saved{{end}}.
Dry run: {{if eq .DryRun "supported"}}set with dry_run: true checks the value and shows the change and requires_approval without saving it{{else if eq .DryRun "card_preview"}}none; use describe and get{{else}}none; use get and describe{{end}}.{{if .Preflight}}
Checked first: {{.Preflight}}.{{end}}
Rollback: {{if .Revert}}each change answers with a receipt whose revert_token, sent back with action revert, sets the old value again through the same checks{{else if .Relayed}}none from here: set the old value again; its answer shows before → after{{else}}set the old value again{{end}}.{{if .Current}}
Now: {{.Current}}{{end}}
