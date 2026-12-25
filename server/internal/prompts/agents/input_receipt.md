{{- if eq .State "held" -}}
{{- if eq .Reason "bypass_permissions" -}}
Claude Desktop is holding this cross-session message because the target is in Bypass permissions. Ask the owner to switch to a mode that prompts for permission, or use a Persona-managed CLI session
{{- else if eq .Reason "permission_mode_mismatch" -}}
Claude held this cross-session message because the two sessions use different permission modes. Check the target's current mode, or use a Persona-managed CLI session
{{- else -}}
Claude is holding this cross-session message for approval under its inbound policy
{{- end -}}
{{- else if eq .State "expired" -}}
Claude's approval window expired before it delivered this message
{{- else if eq .State "unconfirmed" -}}
Persona could not confirm that this message reached the conversation. Check the target before retrying or waiting for a reply
{{- else if eq .State "accepted" -}}
Claude accepted this message into its input queue
{{- else if eq .State "visible" -}}
This message appeared in the target conversation
{{- end -}}
