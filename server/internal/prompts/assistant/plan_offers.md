Nothing started. Someone already knows this, so choose who does it.
{{range .}}“{{.Title}}”{{range .Agents}}
- free Agent {{.Agent}} on {{.Machine}}{{with .Runs}} · {{.}}{{end}} · free since {{.Since}}. It did “{{.Did}}” ({{.Todo}}){{with .Both}}; both name {{join . ", "}}{{end}}.{{with .Last}} Its last task was “{{.}}”.{{end}}{{end}}{{range .Open}}
- {{if .Todo}}open task “{{.Title}}” ({{.Todo}}) {{if .Shared}}also names {{.Shared}}{{else}}has nearly the same title{{end}}{{else}}Agent “{{.Title}}” on {{.Machine}} (session_id={{.Session}}) is at work {{with .Shared}}on {{.}}{{else}}under nearly the same title{{end}}{{end}}.{{end}}
{{end}}Send the plan again with an agent for each task above: a to-do ID for the Agent that did it (leave out tier, model and effort), or "new: <why>", such as "new: parallel" or "new: final review". To go on with an open task itself, use todo_id.
