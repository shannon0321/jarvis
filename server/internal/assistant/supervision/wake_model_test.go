package supervision

import (
	"strings"
	"testing"
	"time"
)

// One supervised goal. Piece 0 requires Main's closeout. Piece 2 depends on it.
// T ready, R running, D delivered, M verified, Q/q question after/before work,
// W timer, w expired, X closed. Turns may end without doing any work.
type wakeState struct {
	pieces                  string
	s, m, ws, wm            bool // supervisor and Main in a turn, wake queued
	submitted, closed, told bool
	ns, nm, parent          int // unanswered reminders and parent closeouts
}

func (x wakeState) ready(i int) bool { return i != 2 || x.pieces[0] == 'X' }

func (x wakeState) next(yield func(wakeState, bool)) {
	if x.closed || x.told {
		return
	}
	idle := func(y wakeState) { yield(y, false) }
	move := func(y wakeState, i int, c byte) {
		y.ns, y.nm = 0, 0
		if i >= 0 {
			y.pieces = x.pieces[:i] + string(c) + x.pieces[i+1:]
		}
		yield(y, true)
	}
	if !x.s && x.ws {
		y := x
		y.s, y.ws = true, false
		idle(y)
	}
	if !x.m && x.wm {
		y := x
		y.m, y.wm = true, false
		idle(y)
	}
	if x.s {
		y := x
		y.s = false
		idle(y)
	}
	if x.m {
		y := x
		y.m = false
		idle(y)
	}
	owesS, owesM := false, x.submitted
	for i, c := range x.pieces {
		y := x
		switch c {
		case 'R':
			y.ws = true
			move(y, i, 'D')
		case 'W':
			y.ws = true
			move(y, i, 'w')
		case 'D', 'w':
			owesS = true
			if x.s {
				move(x, i, 'R')
				move(x, i, 'W')
				if c == 'D' {
					y.wm = true
					move(y, i, 'Q')
					if i == 0 {
						move(y, i, 'M')
					} else {
						move(x, i, 'X')
					}
				}
			}
		case 'T', 'q':
			if !x.ready(i) {
				continue
			}
			if c == 'T' {
				owesS = true
				if x.s {
					if i == 0 {
						y.wm = true
						move(y, i, 'q')
					} else {
						move(x, i, 'R')
					}
				}
			} else {
				owesM = true
			}
			if x.m {
				move(x, i, 'R')
			}
		case 'M', 'Q':
			owesM = true
			if x.m {
				if c == 'Q' {
					y.ws = true
					move(y, i, 'D')
				} else {
					move(x, i, 'X')
					move(x, i, 'R')
				}
			}
		}
	}
	if x.submitted {
		if x.m {
			y := x
			y.closed = true
			yield(y, true)
			y = x
			y.submitted, y.ws, y.parent = false, true, 0
			move(y, -1, 0)
		}
	} else if strings.Trim(x.pieces, "X") == "" {
		owesS = true
		y := x
		if x.s {
			y.submitted, y.wm = true, true
			move(y, -1, 0)
		} else if !x.ws && x.parent < 3 {
			y.ws = true
			y.parent++
			idle(y)
		}
	}
	x.remind(owesS, owesM, idle)
}

func (x wakeState) remind(owesS, owesM bool, idle func(wakeState)) {
	// Collapse each wait to its deadline. Use the watch's actual escalation rule.
	g := goalReminders{seats: map[string]attempts{"supervisor": {count: x.ns}, "main": {count: x.nm}}}
	now := time.Time{}.Add(StallRecoverWithin)
	if owesS {
		target := g.target(NextMove{Actor: "supervisor", Supervisor: "supervisor"}, now, nil)
		if target == "supervisor" && !x.s && !x.ws {
			y := x
			y.ws = true
			y.ns++
			idle(y)
		}
		owesM = owesM || target == "main" || target == "owner"
	}
	if owesM && !x.m && !x.wm {
		switch g.target(NextMove{Actor: "main"}, now, nil) {
		case "main":
			x.wm = true
			x.nm++
			idle(x)
		case "owner":
			x.told = true
			idle(x)
		}
	}
}

func TestWakeModelNeverStrandsAGoalOrLoopsOnEmptyTurns(t *testing.T) {
	t.Parallel()
	for _, start := range []string{"TT", "TTT"} {
		t.Run(start, func(t *testing.T) {
			queue := []wakeState{{pieces: start, s: true}}
			seen := map[wakeState]bool{queue[0]: true}
			idle := map[wakeState][]wakeState{}
			parents := map[wakeState][]wakeState{}
			var ends []wakeState
			dead := 0
			for i := 0; i < len(queue); i++ {
				x := queue[i]
				stuck := !x.closed && !x.told
				if !stuck {
					ends = append(ends, x)
				}
				x.next(func(y wakeState, progress bool) {
					stuck = false
					parents[y] = append(parents[y], x)
					if !progress {
						idle[x] = append(idle[x], y)
					}
					if !seen[y] {
						seen[y] = true
						queue = append(queue, y)
					}
				})
				if stuck {
					dead++
				}
			}
			// Every state must have a route to completion or the owner.
			reached := map[wakeState]bool{}
			for i := 0; i < len(ends); i++ {
				x := ends[i]
				if !reached[x] {
					reached[x] = true
					ends = append(ends, parents[x]...)
				}
			}
			if len(reached) != len(seen) {
				t.Errorf("%d states cannot finish", len(seen)-len(reached))
			}
			// Only wakes and empty turns form a livelock. Rework is real progress.
			color := map[wakeState]int{}
			var visit func(wakeState)
			visit = func(x wakeState) {
				if color[x] == 1 {
					t.Fatalf("endless wake at %+v", x)
				}
				if color[x] == 2 {
					return
				}
				color[x] = 1
				for _, y := range idle[x] {
					visit(y)
				}
				color[x] = 2
			}
			for x := range seen {
				visit(x)
			}
			t.Logf("%d reachable states, %d dead ends, 0 endless wakes", len(seen), dead)
			if dead != 0 {
				t.Fail()
			}
		})
	}
}
