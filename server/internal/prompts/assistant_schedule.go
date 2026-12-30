package prompts

// ScheduleUpdate is schedule_update's reply: what changed on a scheduled task, each before → after, and its next runs.
type ScheduleUpdate struct {
	ID, Label string
	Changes   []ScheduleChange
	Off       bool     // the task is off: it has no next runs
	Zone      string   // the owner's time zone, which Next is in
	Next      []string // the next runs, "01-02 15:04 Mon"
	Repeats   bool     // a one-off this update made repeat
}

// ScheduleChange is one argument of schedule_update as it was and as it is now ("" prints as none).
type ScheduleChange struct{ Field, Before, After string }

func RenderScheduleUpdate(d ScheduleUpdate) string { return render("assistant/schedule_update", d) }

// ScheduleReport is a scheduled run's question or blocker (Blocked), as the main conversation gets it.
type ScheduleReport struct {
	Blocked bool
	Report  string
}

func RenderScheduleReport(d ScheduleReport) string { return render("assistant/schedule_report", d) }
