Possible parents with open subtasks in the same repository. If the task serves the parent's goal, attach it; otherwise leave it standalone:{{range .}}
- “{{.Title}}” ({{.Open}} open subtask{{if ne .Open 1}}s{{end}}): todo_update(id={{.Task}}, part_of={{.ID}}){{end}}
