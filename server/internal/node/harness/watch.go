package harness

// WatchStart resolves the resume cursor. A first watch starts at the tail because
// the subscriber obtains its bounded history separately.
func WatchStart(since, tail int, known, history string) (int, bool) {
	if since > tail || known != "" && known != history {
		return 0, true
	}
	if since <= 0 && known == "" {
		return tail, false
	}
	return max(since, 0), false
}

// ReplayWatch publishes at most eight pages. The last page tells subscribers
// when to catch up using their page cursor. A rewrite also sends an empty tail.
func ReplayWatch(since, tail int, reset bool, push func(int, bool) (int, bool)) bool {
	for page := range 8 {
		if !reset && since >= tail {
			break
		}
		through, ok := push(since, page == 7)
		if !ok {
			return false
		}
		since, reset = through, false
	}
	return true
}
