{{if .Unread}}the owner's rules could not be read, so none went along{{else}}{{len .Names}} of the owner's rules went along ({{.Scope}}): {{join .Names ", "}}{{end}}
