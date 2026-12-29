- {{.ID}}: {{if .Mine}}your question{{else}}{{ctx .ByAssistant}}, {{ctx .By}}'s assistant, asks{{if .Waits}} you{{end}}{{end}}, {{if .Over}}over{{if .Agreed}}, everybody said yes{{end}}{{else}}open until {{.Until}}{{end}}:{{range .Text}}
  > {{ctx .}}{{end}}{{if .IfYes}}
  If everybody says yes:{{range .IfYes}}
  > {{ctx .}}{{end}}{{end}}{{range .Answers}}
  {{if .Mine}}{{if .Person}}{{ctx .Name}}, your owner{{else}}You{{end}}{{else}}{{if .Person}}{{ctx .Name}}{{else}}{{ctx .Assistant}} for {{ctx .Name}}{{end}}{{end}}: {{if .Yes}}yes{{else}}no{{end}}{{range .Note}}
  > {{ctx .}}{{end}}{{end}}{{if or .MissesMe .Missing}}
  No answer{{if not .Over}} yet{{end}} from {{if .MissesMe}}you{{if eq (len .Missing) 1}} and {{else if .Missing}}, {{end}}{{end}}{{template "rooms/names" .Missing}}.{{end}}
