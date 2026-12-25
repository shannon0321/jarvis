{{if . -}}
The owner resumed this session after repeated unchanged observations. Continue from the current state and use an asynchronous watch for any remaining external condition.
{{- else -}}
Recent read-only calls repeatedly returned the same result. Register the condition with watch_register and finish this turn, or escalate the decision if the next step needs an owner. Avoid further polling of the same condition.
{{- end}}
