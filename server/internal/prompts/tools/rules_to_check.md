The owner's standing rules this task was handed. Check the work against each, and send back what breaks one, naming it.
{{range $i, $r := .}}{{inc $i}}. {{ctx $r.Rule}} ({{$r.Name}})
{{end}}
