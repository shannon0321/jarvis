package devicewire

// MethodStartBackendSession requires a Node that understands backend workspace use receipts.
const MethodStartBackendSession = "session.start.backend_workspace"

func IsSessionStart(method string) bool {
	return method == "session.start" || method == MethodStartBackendSession
}
