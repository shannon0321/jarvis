Use list(prefix="<domain>.") → describe(key) → get/set(key). Paging applies only to list. Use dry_run=true only when describe offers it. Wait for the owner on card-backed changes.
{{range .Domains}}- {{.Name}}: {{.Count}} {{if eq .Count 1}}key{{else}}keys{{end}} ({{range $i, $k := .Keys}}{{if $i}}, {{end}}{{$k}}{{end}}{{if .More}}, …{{end}})
{{end}}Routines and follow-ups have their own tools (schedule_followup). Not changeable here: tokens, device credentials, the machines the hub reaches.
