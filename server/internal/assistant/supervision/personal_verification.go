package supervision

// SupervisorVerified reports whether a supervisor's verdict completed
// verification, including legacy hub reviews and non-high-priority judge checks.
func SupervisorVerified(supervisor, state, priority string, r *TaskReview) bool {
	return supervisor != "" && state == "accepted" && r != nil && r.Verdict == "accepted" &&
		!r.UserCheck && (r.By == "" || r.By == "hub" || r.By == "judge" && priority != "high")
}
