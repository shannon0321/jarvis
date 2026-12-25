{{if .Agent}}
{{- if eq .Agent "seated"}}A supervisor Agent supervises {{.Count}} open to-do{{if ne .Count 1}}s{{end}} of {{.ID}}.
{{- else if eq .Agent "starting"}}A supervisor Agent is starting for {{.ID}} and takes over {{.Count}} open to-do{{if ne .Count 1}}s{{end}}. Until then you supervise.
{{- else}}A supervisor Agent starts for {{.ID}} as soon as an Agent works on it.
{{- end}} The Agents at work are neither restarted nor told. It closes ordinary subtasks itself. You close the request, and subtasks that declared an irreversible action or wait for the user.
{{- with .Kept}} You keep supervising {{join . ", "}}: chosen so, or their model profile has a supervisor of its own.{{end}}
{{- else}}You supervise {{.ID}} and its subtasks. The Agents at work are neither restarted nor told.
{{- end}}
{{- with .Mine}} Yours again, and where each stands:{{range .}}
- {{template "shared/standing" .}}{{end}}{{end}}
