package agy

import (
	"context"
	"testing"
)

func TestPaneCallerRequiresTheForegroundJobInThePeerLineage(t *testing.T) {
	t.Parallel()
	sessions := map[string]string{"agy-first": "w1:p1", "agy-second": "w1:p2"}
	processes := func(_ context.Context, pane string) ([]int, error) {
		return map[string][]int{"w1:p1": {10}, "w1:p2": {20}}[pane], nil
	}
	for _, tc := range []struct {
		pids []int
		want string
	}{
		{[]int{50, 30, 10}, "agy-first"},
		{[]int{50, 20}, "agy-second"},
		{[]int{50, 30, 11}, ""},
		{[]int{50, 20, 10}, ""},
	} {
		if got := PaneCaller(t.Context(), tc.pids, sessions, processes); got != tc.want {
			t.Errorf("peer lineage %v: got %q, want %q", tc.pids, got, tc.want)
		}
	}
}
