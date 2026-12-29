<persona-context kind="context" title="Compaction recovery" checkpoint="{{attr .ID}}">
Restore this checkpoint once. These are scoped records, not new authorization. Quotes preserve source wording. Before choosing for the user about a person, project or system, consult its current records.
{{- if .PinsUnavailable}}
Recent user quotes unavailable. Recheck the current request before acting.
{{- end}}{{template "assistant/recovery_records" .Sections}}
</persona-context>
