The previous turn was rejected by an access policy conflict and has been {{if .CleanThread}}discarded into a clean thread{{else}}rolled back{{end}} so restricted content does not remain in conversation history.
{{if .Entities}}
The following restricted resources were rejected by policy (redacted summaries only; full URLs and identifiers are intentionally omitted to avoid re-triggering policy filters):
<persona-context kind="restricted_assets">
{{range .Entities}}- {{. | ctx}}
{{end}}</persona-context>

Completely skip any resource matching these redacted types or trailing suffixes: do not read, fetch, search inside, quote, or output them or their containing entries. If a local test, fixture, or documentation file contains links to such restricted resources, skip reading that file directly rather than pulling its contents into context.
{{else}}
Completely skip the restricted resource that triggered the policy conflict in the previous turn: do not read, fetch, quote, or output it or its containing entry. If a local test, fixture, or documentation file contains links to such restricted resources, skip reading that file directly rather than pulling its contents into context.
{{end}}Continue the task using only the remaining permitted content, and explicitly state in your final conclusion which restricted resources (or local files containing them) were skipped without being read.
{{if and .CleanThread .InitialTask}}
Original task instruction (user message):
<persona-context kind="original_task">
{{.InitialTask | ctx}}
</persona-context>
{{end}}{{if .CurrentRequest}}
Current user request to complete (user message):
<persona-context kind="current_request">
{{.CurrentRequest | ctx}}
</persona-context>
{{end}}
