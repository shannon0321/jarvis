{{range .Blocks}}{{if and .Facts (not .Gone)}}Reports require independent checks. Recheck missing, conflicting, expired or live evidence.
{{break}}{{end}}{{end}}{{range .Blocks}}
{{template "assistant/supervise_block" .}}
{{end}}{{with .Rules}}
How to handle {{if eq (len .) 1}}this signal{{else}}these signals{{end}}:{{range .}}
{{.}}{{end}}
{{end}}
