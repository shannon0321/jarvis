package extwire

// The Inbox's routes an extension's or scoped device's token may call. The translate route stays out,
// for full credentials only.
func init() {
	addRouteScopes(map[string]string{
		"POST /api/v1/inbox/messages": ScopeInboxIngest,
	})
}
