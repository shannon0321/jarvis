The owner's standing rules for this work. They hold over AGENTS.md, any document and your own memory.
If your task goes against one, ask your supervisor before you go on. A supervisor sends back work that breaks one and names it.
{{range $i, $r := .Rules}}{{inc $i}}. {{ctx $r.Rule}} ({{$r.Name}})
{{end}}{{with .Left}}{{.}} more did not fit here; knowledge_search finds them.
{{end}}
