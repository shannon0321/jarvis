package sessionwait

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

var now = time.Date(2026, 12, 25, 6, 42, 27, 0, time.UTC)

func ago(d time.Duration) time.Time { return now.Add(-d) }

// idle is an Agent whose turn ended 38 seconds ago, as the manager has dressed its row when it asks for the wait.
func idle(change ...func(*proto.Session)) proto.Session {
	ended := ago(38 * time.Second)
	s := proto.Session{MachineID: "m", SessionID: "s", Agent: "agy", Status: proto.StatusIdle, State: proto.StateIdle, UpdatedAt: ended, CompletedAt: &ended}
	for _, c := range change {
		c(&s)
	}
	return s
}

func command(text string, since time.Duration) func(*proto.Session) {
	return func(s *proto.Session) {
		s.Background = append(s.Background, proto.BackgroundTask{ID: text, Kind: proto.TaskKindShell, Command: text, StartedAt: ago(since)})
		s.BackgroundWorking = true
	}
}

func timer(in time.Duration, prompt string) func(*proto.Session) {
	return func(s *proto.Session) {
		at := now.Add(in)
		f := proto.SessionFacets{}
		if s.Facets != nil {
			f = *s.Facets
		}
		f.Timers = append(f.Timers, proto.TaskFacet{ID: prompt, Kind: proto.TaskKindTimer, Status: proto.TaskStatusScheduled, Timer: &proto.TimerSpec{NextAt: at, MaxRuns: 1, Prompt: prompt}})
		s.Facets, s.Loop = &f, &proto.LoopInfo{Kind: "wakeup", NextAt: at, Prompt: prompt}
	}
}

func agent(id string) func(*proto.Session) { return func(s *proto.Session) { s.Agent = id } }

func work(w proto.WorkState) func(*proto.Session) {
	return func(s *proto.Session) { w.Phase = proto.WorkBlocked; s.Work = &w }
}

func limited(reset *time.Time) func(*proto.Session) {
	return func(s *proto.Session) {
		s.TurnError, s.TurnErrorKind, s.TurnErrorResetsAt = "You've hit your usage limit", proto.TurnErrorUsageLimit, reset
	}
}

func TestMoving(t *testing.T) {
	for _, c := range []struct {
		name string
		s    proto.Session
		want bool
	}{
		{"nothing runs", idle(), false},
		{"tests run on", idle(command("go test ./...", 6*time.Minute)), true},
		{"a command nobody can name", idle(command("./render --all", 3*time.Minute)), true},
		{"it watches CI", idle(command("gh run watch 12345", 3*time.Minute)), false},
		{"it sleeps", idle(command("sleep 300", time.Minute)), false},
		{"it polls", idle(command(`until curl -sf localhost:8080; do sleep 5; done`, time.Minute)), false},
		{"it follows a log", idle(command("tail -f build.log", time.Minute)), false},
		{"tests run while another command waits", idle(command("sleep 300", time.Minute), command("make test", time.Minute)), true},
		{"a development server", idle(command("npm run dev", time.Minute)), false},
		{"a file server", idle(command("python3 -m http.server 8080", time.Minute)), false},
		{"a build of the same tool", idle(command("npx vite build", time.Minute)), true},
		{"it hangs since two hours", idle(command("go test ./...", 2*time.Hour)), false},
		{"nobody tells Codex that a command ended", idle(agent("codex"), command("go test ./...", time.Minute)), false},
		{"Antigravity is told", idle(agent("agy"), command("go test ./...", time.Minute)), true},
		{"a Codex subagent works", idle(agent("codex"), func(s *proto.Session) { s.Subagents = []proto.Subagent{{ID: "c", Running: true}} }), true},
		{"a subagent is done", idle(func(s *proto.Session) { s.Subagents = []proto.Subagent{{ID: "c"}} }), false},
		{"a workflow runs", idle(func(s *proto.Session) { s.Workflows = []proto.Workflow{{TaskID: "w", Running: true}} }), true},
		{"a monitor watches", idle(func(s *proto.Session) {
			s.Background = []proto.BackgroundTask{{ID: "m", Kind: proto.TaskKindMonitor, StartedAt: ago(time.Minute)}}
		}), false},
	} {
		if got := Moving(&c.s, now); got != c.want {
			t.Errorf("%s: moving %v, want %v", c.name, got, c.want)
		}
	}
}

func TestOf(t *testing.T) {
	reset, wake, over := now.Add(48*time.Minute), now.Add(12*time.Minute), ago(11*time.Minute)
	ended := ago(38 * time.Second)
	wait := func(kind, who, what string, until, since time.Time, more int) *proto.SessionWait {
		return &proto.SessionWait{Kind: kind, Who: who, What: what, Until: until, Since: since, More: more}
	}
	for _, c := range []struct {
		name string
		s    proto.Session
		want *proto.SessionWait
	}{
		{"nothing brings it back", idle(), nil},
		// the minute of the owner's picture: a timer of 60 seconds, the turn over since 38
		{"its own timer", idle(timer(20*time.Second, "Look at the approval again")), wait("timer", "", "Look at the approval again", now.Add(20*time.Second), ended, 0)},
		{"a timer that rang a moment ago", idle(timer(-4*time.Minute, "again")), wait("timer", "", "again", ago(4*time.Minute), ended, 0)},
		{"a timer that woke nobody", idle(timer(-5*time.Minute, "again")), nil},
		{"the soonest of several", idle(timer(time.Hour, "late"), timer(time.Minute, "soon")), wait("timer", "", "soon", now.Add(time.Minute), ended, 1)},
		{"a cron, whose next time is not known", idle(func(s *proto.Session) { s.Loop = &proto.LoopInfo{Kind: "cron", Cron: "0 * * * *", Prompt: "hourly"} }), wait("timer", "", "hourly", time.Time{}, ended, 0)},
		{"a command that only waits", idle(command("gh run watch 12345", 3*time.Minute)), wait("command", "", "gh run watch 12345", time.Time{}, ago(3*time.Minute), 0)},
		{"a monitor", idle(func(s *proto.Session) {
			s.Background = []proto.BackgroundTask{{ID: "m", Kind: proto.TaskKindMonitor, Description: "watch the deploy", StartedAt: ago(time.Minute), ExpiresAt: &reset}}
		}), wait("command", "", "watch the deploy", time.Time{}, ago(time.Minute), 0)},
		{"a monitor past its time", idle(func(s *proto.Session) {
			s.Background = []proto.BackgroundTask{{ID: "m", Kind: proto.TaskKindMonitor, StartedAt: ago(time.Hour), ExpiresAt: &over}}
		}), nil},
		{"a command comes before a timer", idle(command("sleep 300", time.Minute), timer(time.Hour, "again")), wait("command", "", "sleep 300", time.Time{}, ago(time.Minute), 1)},
		{"a timer while tests run", idle(command("make test", 3*time.Minute), timer(time.Minute, "again")), nil},
		{"a server that nobody waits for", idle(command("npm run dev", time.Minute)), nil},
		{"Codex sleeps through a command", idle(agent("codex"), command("gh run watch 1", time.Minute)), nil},
		{"a usage limit", idle(limited(&reset)), wait("model", "", "", reset, ended, 0)},
		{"a usage limit without a time", idle(limited(nil)), wait("model", "", "", time.Time{}, ended, 0)},
		{"a usage limit that is over", idle(limited(&over)), nil},
		{"the model failed for a moment", idle(func(s *proto.Session) { s.TurnError, s.TurnErrorKind = "529", proto.TurnErrorTransient }, work(proto.WorkState{On: proto.WaitTransient, Line: "continuing", WakeAt: &wake})),
			wait("model", "", "continuing", wake, ended, 0)},
		{"another Agent", idle(work(proto.WorkState{On: proto.WaitAgent, Wait: "The hotel search finishes", WakeAt: &wake, Agent: &proto.WorkAgent{Label: "Hotel search"}})),
			wait("agent", "Hotel search", "The hotel search finishes", wake, ended, 0)},
		{"something outside", idle(work(proto.WorkState{On: proto.WaitExternal, Wait: "The deploy finishes", WakeAt: &wake}), timer(time.Minute, "again")),
			wait("outside", "", "The deploy finishes", wake, ended, 1)},
		{"it waits for the owner", idle(work(proto.WorkState{On: proto.WaitUser, Line: "Which one?"}), func(s *proto.Session) { s.AwaitsReply = true }, timer(time.Minute, "again")), nil},
		{"unread, and it goes on by itself", idle(timer(time.Minute, "again"), func(s *proto.Session) { s.State = proto.StateUnread }), wait("timer", "", "again", now.Add(time.Minute), ended, 0)},
	} {
		if got := Of(&c.s, now); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s:\n got  %+v\n want %+v", c.name, got, c.want)
		}
	}
}

func TestAWaitIsOneShortLine(t *testing.T) {
	long := "Look at the approval\nof the release,\tand if it has passed go on with the second region, then the third, and write down what each of them took"
	s := idle(timer(time.Minute, long))
	if w := Of(&s, now); w == nil || len([]rune(w.What)) != maxWhat+1 || w.What[:21] != "Look at the approval " {
		t.Fatalf("%+v", w)
	}
}

// A to-do's view carries the wait of its Agent's row as it is: the two types convert, and are written alike.
func TestARowAndAViewWriteAWaitAlike(t *testing.T) {
	w := proto.SessionWait{Kind: "timer", Who: "who", What: "what", Until: now, Since: ago(time.Minute), More: 2}
	row, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	view, err := json.Marshal(assistantwire.TodoWait(w))
	if err != nil || string(row) != string(view) {
		t.Errorf("the row writes %s, the view %s (%v)", row, view, err)
	}
}

// The shared to-do cases hold their Agents' rows as the manager sends them: each carries the wait that Of gives it.
func TestTheSharedCasesCarryTheWaitOfTheirRows(t *testing.T) {
	seen := 0
	for _, file := range []string{"todo-view/todo_view.json", "todo-counts/todo_counts.json"} {
		raw, err := os.ReadFile("../../../../spec/fixtures/" + file)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Cases []struct {
				Name  string `json:"name"`
				Input struct {
					Now      time.Time       `json:"now"`
					Sessions []proto.Session `json:"sessions"`
				} `json:"input"`
			} `json:"cases"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		for _, c := range doc.Cases {
			for _, s := range c.Input.Sessions {
				if s.Wait != nil {
					seen++
				}
				if got := Of(&s, c.Input.Now); !reflect.DeepEqual(got, s.Wait) {
					t.Errorf("%s, %s: the row carries %+v, the manager writes %+v", c.Name, s.SessionID, s.Wait, got)
				}
			}
		}
	}
	if seen < 15 {
		t.Errorf("only %d rows of the shared cases wait", seen)
	}
}

// A wait never stands beside an open turn, a start, a question or a computer out of reach, and work that moves is never a
// wait: whatever the row is made of.
func TestAWaitNeverStandsBesideATurn(t *testing.T) {
	reasons := map[string]func(*proto.Session){
		"timer": timer(time.Minute, "again"), "command": command("gh run watch 1", time.Minute), "limit": limited(nil),
		"agent": work(proto.WorkState{On: proto.WaitAgent}), "outside": work(proto.WorkState{On: proto.WaitExternal, Wait: "CI"}),
	}
	facets := func(change func(*proto.SessionFacets)) func(*proto.Session) {
		return func(s *proto.Session) {
			f := proto.SessionFacets{}
			if s.Facets != nil {
				f = *s.Facets
			}
			change(&f)
			s.Facets = &f
		}
	}
	busy := map[string]func(*proto.Session){
		"works":     func(s *proto.Session) { s.Status, s.State = proto.StatusWorking, proto.StateWorking },
		"thinks":    facets(func(f *proto.SessionFacets) { f.TurnPhase = proto.TurnPhaseThinking }),
		"executes":  facets(func(f *proto.SessionFacets) { f.TurnPhase = proto.TurnPhaseExecuting }),
		"open turn": facets(func(f *proto.SessionFacets) { f.Turn = &proto.TurnState{ID: "t", Open: true} }),
		"asks":      func(s *proto.Session) { s.Status, s.State = proto.StatusBlocked, proto.StateNeedsYou },
		"has a card": func(s *proto.Session) {
			s.PendingInteractions = 1
		},
		"starts":  func(s *proto.Session) { s.Starting = true },
		"offline": func(s *proto.Session) { s.Status, s.State = proto.StatusOffline, proto.StateOffline },
		"cut off": func(s *proto.Session) { s.Status, s.State = proto.StatusInterrupted, proto.StateOffline },
		"moves":   command("go test ./...", time.Minute),
	}
	for name, reason := range reasons {
		rest := idle(reason)
		w := Of(&rest, now)
		if w == nil || Moving(&rest, now) {
			t.Errorf("%s: at rest it waits %+v and moves %v", name, w, Moving(&rest, now))
		} else if w.Kind == "" || w.Kind != name && name != "limit" || name == "limit" && w.Kind != assistantwire.TodoWaitKindModel {
			t.Errorf("%s: kind %s", name, w.Kind)
		}
		for what, change := range busy {
			s := idle(reason, change)
			if w := Of(&s, now); w != nil {
				t.Errorf("%s while it %s: %+v", name, what, w)
			}
		}
	}
}

func TestHasOneShotTimerDistinguishesOneShotFromRepeatingAndExpired(t *testing.T) {
	t.Parallel()
	oneShot := idle(timer(90*time.Second, "check deploy"))
	if !HasOneShotTimer(&oneShot, now) {
		t.Fatal("active 90s one-shot timer should be true")
	}
	if HasOneShotTimer(&oneShot, now.Add(90*time.Second+late)) {
		t.Fatal("expired one-shot timer past late should be false")
	}
	cron := idle(func(s *proto.Session) {
		s.Facets = &proto.SessionFacets{Timers: []proto.TaskFacet{{
			Status: proto.TaskStatusScheduled,
			Timer:  &proto.TimerSpec{NextAt: now.Add(time.Minute), Cron: "*/5 * * * *", Prompt: "patrol"},
		}}}
	})
	if HasOneShotTimer(&cron, now) {
		t.Fatal("repeating cron timer should not count as one-shot")
	}
	interval := idle(func(s *proto.Session) {
		s.Facets = &proto.SessionFacets{Timers: []proto.TaskFacet{{
			Status: proto.TaskStatusScheduled,
			Timer:  &proto.TimerSpec{NextAt: now.Add(time.Minute), IntervalS: 300, Prompt: "patrol"},
		}}}
	})
	if HasOneShotTimer(&interval, now) {
		t.Fatal("repeating interval timer should not count as one-shot")
	}
	interval.Facets.Timers[0].Timer.MaxRuns = 2
	if HasOneShotTimer(&interval, now) {
		t.Fatal("a bounded repeat is still a repeat")
	}
}
