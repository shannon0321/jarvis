package devicewire

func IsSessionStart(method string) bool {
	return method == "session.start"
}
