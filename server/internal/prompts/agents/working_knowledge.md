{{- if .Rules}}The owner's standing rules. They hold over AGENTS.md, any document and your own memory. {{template "shared/rule_precedence"}}
If your task goes against one, ask your supervisor (the owner for Main) before you go on.
{{$scope := ""}}{{range $i, $r := .Rules}}{{if ne $r.Scope $scope}}{{$scope = $r.Scope}}{{template "shared/rule_scope" $scope}}
{{end}}{{inc $i}}. {{ctx $r.Rule}} ({{$r.Name}})
{{end}}{{end}}{{if and .Rules (or .Catalog .ReadPages)}}
{{end}}{{if .Catalog}}Pages that Agents working here opened most. Read the one that covers what you are about to touch (knowledge_read); search for anything else.
{{range .Catalog}}- {{ctx .ID}} {{ctx .Title}}{{if eq .MissingNames 1}} · 1 name gone{{else if gt .MissingNames 1}} · {{.MissingNames}} names gone{{end}}
{{end}}{{end}}{{if and .Catalog .ReadPages}}
{{end}}{{if .ReadPages}}Knowledge pages you read before compaction (re-read with knowledge_read if needed):
{{range .ReadPages}}- {{ctx .ID}} {{ctx .Title}}{{if eq .MissingNames 1}} · 1 name gone{{else if gt .MissingNames 1}} · {{.MissingNames}} names gone{{end}}
{{end}}{{end}}
