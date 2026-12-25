{{if .Owner}}This worker's decision is waiting for the owner. Wait for the upper conversation to relay the decision.
{{else if .ForwardedToMain}}Main holds this question after it was escalated. Main can answer the existing card or pass it to the owner.
{{else}}This worker's supervisor owns its pending question. Let that supervisor handle it, or relay an instruction from the owner.
{{end -}}
