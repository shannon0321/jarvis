Persona · supervision: {{len .Blocks}} of your to-do's tasks need you. This message is not from the user.
{{range .Blocks}}
{{template "assistant/supervise_block" .}}
{{end}}{{with .Rules}}
How to handle {{if eq (len .) 1}}this signal{{else}}these signals{{end}}:{{range .}}
{{.}}{{end}}
{{end}}
Reply and write task_review summaries in {{lang .Language}}.
Continue the goal. Await Main after escalation. Only ongoing work needs task_review(wait) or agent_send(next_check_in).
