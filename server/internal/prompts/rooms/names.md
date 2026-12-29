{{range $i, $n := .}}{{if $i}}{{if eq (inc $i) (len $)}} and {{else}}, {{end}}{{end}}{{ctx $n}}{{end}}
