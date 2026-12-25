Monitor and review the Agents working on these to-dos. What was told before is not told again: start with what is delivered, stopped or asked. Check a worker on another computer with machine_exec through persona_call, read-only.
{{range .Todos}}
- {{template "shared/standing" .}}{{range $i, $c := .Criteria}}
  {{inc $i}}. {{$c}}{{end}}
{{end}}
