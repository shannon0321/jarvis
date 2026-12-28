{{range .State}}
[state | {{.Source}}] {{.Text}}{{end}}{{range .Finished}}
[finished work | {{.Source}}] {{.Text}}{{end}}{{if .Finished}}
A follow-up goes to the Agent of finished work with task_plan and agent: its to-do ID.{{end}}{{range .Rules}}
[rule | {{.Source}}] {{.Text}}{{end}}{{range .Decisions}}
[owner decision | {{.Source}}] {{.Text}}{{end}}{{with .FoldedDecisions}}
[owner decision | closed to-dos] {{.}} older on closed to-dos, left out (todo_get reads them){{end}}{{range .Pins}}
[owner quote | {{.Source}}] {{.Text}}{{end}}{{if .Knowledge}}
Knowledge pages to re-read if needed (knowledge_read accepts entity IDs):{{end}}{{range .Knowledge}}
[knowledge | {{.Source}}] {{.Text}}{{end}}{{if .Images}}
Pictures from recent owner turns are not carried over; these lines only index them. Ask for one again if it is still needed.{{end}}{{range .Images}}
[owner image | {{.Source}}] {{.Text}}{{end}}
