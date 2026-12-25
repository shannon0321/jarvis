package assistant

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

// What an acceptance took is the rounds since the task was last accepted, not the ledger's running count: a task
// accepted, reopened and accepted again is not charged its earlier rounds twice.
func TestReworkedSinceAccepted(t *testing.T) {
	r := func(verdicts ...string) Supervision {
		var v Supervision
		for _, verdict := range verdicts {
			v.Reviews = append(v.Reviews, TaskReview{Verdict: verdict})
		}
		return v
	}
	for _, c := range []struct {
		v    Supervision
		want int
	}{
		{r(), 0},
		{r(reviewAccepted), 0},
		{r(reviewRework), 1},
		{r(reviewRework, reviewRework, reviewAccepted), 2},
		{r(reviewRework, reviewRework, reviewAccepted, reviewRework, reviewAccepted), 1},
		{r(reviewRework, reviewAccepted, reviewRework), 1},
		{r(reviewRework, verdictNeedsUser, reviewParked, reviewRework, reviewAccepted), 2},
	} {
		if got := reworkedSinceAccepted(c.v); got != c.want {
			t.Errorf("%v: %d rounds, want %d", c.v.Reviews, got, c.want)
		}
	}
}

// planUpdateStore is planMemStore whose plans can also change state, so a task_plan starts on it.
type planUpdateStore struct{ *planMemStore }

func (m planUpdateStore) UpdateTaskPlan(_ context.Context, id, from, to string, tasks json.RawMessage, at time.Time) (bool, error) {
	m.pmu.Lock()
	defer m.pmu.Unlock()
	p, ok := m.plans[id]
	if !ok || p.State != from {
		return false, nil
	}
	p.State, p.Tasks, p.UpdatedAt = to, tasks, at
	m.plans[id] = p
	return true, nil
}
