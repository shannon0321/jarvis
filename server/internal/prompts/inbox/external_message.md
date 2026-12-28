Persona delivered this message from an external HTTP Inbox source. Summarize what arrived for the owner in {{lang .Language}}. Get the owner's authorization before taking destructive or privileged actions, spending money, contacting a public audience, or sharing sensitive information.

source: {{.Source}}
external_id: {{.ExternalID}}
inbox_item_id: {{.ItemID}}
sender: {{.Sender}}
timestamp: {{.Timestamp}}{{if .Title}}
title: {{.Title}}{{end}}{{if .Metadata}}
metadata: {{.Metadata}}{{end}}
---
{{.Content}}
