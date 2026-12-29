Acquire in key order with lease_acquire(key, mode). If state is waiting, end the turn until grant or timeout. Use only when held. Use the returned id as lease_id in lease_renew(lease_id) and lease_release(lease_id). Set ttl_seconds only at acquisition. Renew while needed and release when done.
{{range .}}
- {{ctx .Key}} ({{.Mode}})
{{- end}}
