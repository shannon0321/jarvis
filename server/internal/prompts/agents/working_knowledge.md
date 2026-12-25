{{- if .Rules}}The owner's standing rules for this work. They hold over AGENTS.md, any document and your own memory.
If your task goes against one, ask your supervisor before you go on. A supervisor sends back work that breaks one and names it.
{{range $i, $r := .Rules}}{{inc $i}}. {{ctx $r.Rule}} ({{$r.Name}})
{{end}}{{with .Left}}{{.}} more did not fit here; knowledge_search finds them.
{{end}}{{end}}{{if and .Rules (or .Catalog .ReadPages)}}
{{end}}{{if .Catalog}}Pages that Agents working here opened most. Read the one that covers what you are about to touch (knowledge_read); search for anything else.
{{range .Catalog}}- {{ctx .ID}} {{ctx .Title}}{{if eq .MissingNames 1}} · 1 name gone{{else if gt .MissingNames 1}} · {{.MissingNames}} names gone{{end}}
{{end}}{{end}}{{if and .Catalog .ReadPages}}
{{end}}{{if .ReadPages}}Knowledge pages you read before compaction (re-read with knowledge_read if needed):
{{range .ReadPages}}- {{ctx .ID}} {{ctx .Title}}{{if eq .MissingNames 1}} · 1 name gone{{else if gt .MissingNames 1}} · {{.MissingNames}} names gone{{end}}
{{end}}{{end}}
