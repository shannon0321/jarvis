package assistant

import "time"

// wrongDoneWithin is the interval in which supervision counts a judge-closed to-do's reopening as a mistaken close.
const wrongDoneWithin = 24 * time.Hour

// Work events for reopened to-dos and supervised tasks sent back for rework.
const (
	// todoReopenedEvent: a done to-do was reopened, whichever way (by hand, a change asked on its "Please verify"
	// card, its agent set to work again). Detail: todo, done_by as it was, judge (closedByJudge), after (how many
	// seconds it had been done).
	todoReopenedEvent = "todo_reopened"
	// reviewReworkEvent: task_review sent a supervised task back (rework; one past the last round, which goes to the
	// user instead, too). Detail: todo, judged_done (it was waiting for review because the judge found it done).
	reviewReworkEvent = "review_rework"
)
