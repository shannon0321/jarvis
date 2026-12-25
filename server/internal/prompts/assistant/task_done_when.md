Acceptance criteria (check each one):
{{range $i, $c := .Criteria}}{{inc $i}}. {{$c}}
{{end}}Give proof or gaps by number, met or not_met. Use removed only in prose if the specification dropped it.
{{template "shared/read_scope" .}}
