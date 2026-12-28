<persona-decision-resumed />
decision={{.ID}}{{if .Custom}} custom=true{{end}} answer={{.Answer}}{{if .Note}} note={{.Note}}{{end}}
{{with .Last}}The Agent of {{$.Todo}} has stopped, saying: {{.}}
{{end}}{{if .Custom}}The owner gave a custom decision for "{{.Question}}"{{else}}The owner answered "{{.Question}}"{{end}}{{if .Todo}}; it is kept as a decision of {{.Todo}}{{end}}. Act on it now; don't ask again.
