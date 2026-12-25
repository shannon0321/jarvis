Persona refused this {{.Action}} command{{with .Todo}} for to-do {{.}}{{end}}: {{if not .Effect -}}
an irreversible action runs only in an effect task (phase "effect"), after its verify task was accepted. Report what you found to your supervisor instead.
{{- else -}}
{{join .Blockers ", "}} must be accepted by review first. Wait for that, or report to your supervisor.
{{- end}}
