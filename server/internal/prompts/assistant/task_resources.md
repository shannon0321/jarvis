Obtain these named resource leases before using the resources. Use lease_acquire and stop the turn if queued. Persona resumes the session on a grant or timeout. Renew leases while needed and release them when finished. Acquire multiple leases in key order.
{{range .}}
- {{ctx .Key}} ({{.Mode}})
{{- end}}
