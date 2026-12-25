<persona-context kind="gated-cli">Use the mapped tools with the CLI arguments. Direct shell calls have no credentials.
{{range $i, $gate := .}}{{if $i}}, {{end}}`{{ctx $gate.Command}}` → `{{ctx $gate.Tool}}`{{end}}</persona-context>
