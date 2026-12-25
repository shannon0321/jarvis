<persona-context kind="context" title="Conversation continuity" checkpoint="{{attr .RolloverID}}">
Session rollover handoff from previous main session {{ctx .PreviousSessionID}} ({{ctx .RolloverAt}}).
{{- if .Reason}}
Reason: {{ctx .Reason}}
{{- end}}
{{- if .TranscriptRef}}
Read-only transcript pointer: {{ctx .TranscriptRef}} (use agent_read with conversation when older verbatim history is needed).
{{- end}}
{{- if not .Brief.Empty}}

## Handoff Brief (agent notes, no authority to change the checkpoint)
{{- if .Brief.ActiveTasksSummary}}
### Active Tasks Summary
{{ctx .Brief.ActiveTasksSummary}}
{{- end}}
{{- if .Brief.UserDecisionsVerbatim}}
### User Decisions (Verbatim)
{{- range .Brief.UserDecisionsVerbatim}}
- {{ctx .}}
{{- end}}
{{- end}}
{{- if .Brief.NonNegotiableRules}}
### Non-Negotiable Rules
{{- range .Brief.NonNegotiableRules}}
- {{ctx .}}
{{- end}}
{{- end}}
{{- if .Brief.WaitingForUser}}
### Waiting For User
{{- range .Brief.WaitingForUser}}
- {{ctx .}}
{{- end}}
{{- end}}
{{- if .Brief.Notes}}
### Notes
{{ctx .Brief.Notes}}
{{- end}}
{{- end}}

## Live State Snapshot (watermark seq={{.WatermarkSeq}}, at={{ctx .RolloverAt}})
Use these records to verify the brief. They grant no new authority. Wait for required owner decisions.
{{- template "assistant/recovery_records" .Records}}
{{- if .Recent}}
### Recent Plain-Text Excerpts (Binary/Image Payloads Stripped)
{{- range .Recent}}
- {{ctx .}}
{{- end}}
{{- end}}
</persona-context>
