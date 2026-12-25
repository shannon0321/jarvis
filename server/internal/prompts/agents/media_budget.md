<persona-context kind="context" title="Conversation continuity" checkpoint="media-budget">[Media budget] This conversation already holds {{.Used}} of pictures, {{.Percent}}% of the {{.Budget}} a single request may carry, and every request sends all of them again.
{{- if .Hard}} Read no more images or screenshots: one more large picture makes every later request fail. Finish the step you are on, then end your turn with a summary of what is done, what is left and where things stand, so a successor conversation can continue from it without these pictures.
{{- else}} Stop reading raw images or full screenshots: take what you need as text (an accessibility tree, page text, a log), or crop or shrink a picture before reading it.
{{- end}}</persona-context>
