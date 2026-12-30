Task {{.Task}} has used {{.Round}} rework rounds. Should it get {{.More}} more rounds on the same task?

I recommend continuing on this task with a smaller piece, another Agent, or another model.
To approve and send the next round, call task_review on {{.Task}} with rework.approve_question set to {{.Question}} and the gaps to address. You can accept if the evidence supports acceptance.

Latest gaps
{{ctx .Gaps}}
{{with .Earlier}}
Earlier question
{{ctx .}}
{{end}}
