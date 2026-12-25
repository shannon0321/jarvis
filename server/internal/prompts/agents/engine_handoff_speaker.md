{{- /* Ported from cindy's agentHandoff.ts (Apache-2.0) and modified; see NOTICE. */ -}}
{{if eq .Who "persona"}}Persona app message, not the user{{else if eq .Who "agent"}}Agent session {{ctx .From}}, not the user{{else}}User{{end}}
