(Persona: new task {{.Todo}}.{{with .Last}} {{.}} is closed. Files may have changed since {{$.Since}}, so read again what you rely on.{{end}}{{with .Cwd}} Work in {{ctx .}}.{{end}})
