[Tasks Watch] stalled={{.Stalled}} ({{range $i, $t := .Tasks}}{{if $i}}; {{end}}{{$t.ID}}: {{$t.Words}} {{$t.For}}{{end}}{{with .More}}; +{{.}} more{{end}}); todo_get <id> for details
