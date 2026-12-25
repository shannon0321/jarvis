{{if .Restored}}Restored the last known good setup; the change on probation is dropped.
{{end}}Now: {{template "assistant/recovery_setup" .Current}}
Last known good: {{with .Good}}{{template "assistant/recovery_setup" .}}, completed a main turn at {{.At}}{{else}}none yet (it is kept when a main turn succeeds){{end}}
Probation: {{with .Probation}}{{.Key}} since {{.Since}}: the next main turn keeps it, or goes back to the last known good setup when it fails signed out, with a refused key, an unknown model or a missing launcher{{else}}none{{end}}
{{if .CanRestore}}action restore goes back to the last known good setup.{{else}}Nothing to restore: the setup in effect is the last known good one, or none is known.{{end}}
