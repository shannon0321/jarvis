<persona-decision-resumed />
{{range .Items}}- decision={{.ID}}{{if .Question}} title={{.Question}}{{end}}{{if .Custom}} kind=owner_custom_decision{{end}}{{if .Answer}} answer={{.Answer}}{{end}}{{if .Outcome}} outcome={{.Outcome}}{{end}}{{if .Ref}} ref={{.Ref}}{{end}}{{if .Evidence}} evidence={{.Evidence}}{{end}}{{if .Note}} note={{.Note}}{{end}}{{if .Todo}} todo={{.Todo}}{{end}}
{{end}}{{range .Items}}{{if .Last}}The Agent of {{.Todo}} has stopped, saying: {{.Last}}
{{end}}{{end}}The owner resolved {{len .Items}} decisions in one batch (items marked kind=owner_custom_decision are free-form owner custom decisions; call decision_get if you need full details). Act on all of them now; don't ask again.
