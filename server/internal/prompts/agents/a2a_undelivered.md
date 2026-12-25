(Persona: {{if .Pending}}delivery update for your message to the Agent session “{{ctx .Title}}” (session_id {{.Session}} on machine_id {{.Machine}}). {{ctx .Why}}.{{else}}{{if .Start}}the Agent you started with a2a_create on machine_id {{.Machine}} never got your first message. {{ctx .Why}}{{else}}your message to the Agent session “{{ctx .Title}}” (session_id {{.Session}} on machine_id {{.Machine}}) was not delivered: {{ctx .Why}}{{end}}. No answer will come from it, so do not wait for one; decide what to do instead.{{end}} Your message began:)

{{.Text}}
