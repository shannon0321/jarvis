package terminalwait

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

var started = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

type recorder struct {
	mu     sync.Mutex
	events []map[string]any
	routes map[string]http.HandlerFunc
}

func (r *recorder) event(_ context.Context, ev map[string]any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, ev)
}

func (r *recorder) handle(pattern string, fn http.HandlerFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.routes[pattern] = fn
}

func (r *recorder) last(t *testing.T) []Terminal {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.events) == 0 {
		t.Fatal("no event was sent")
	}
	ev := r.events[len(r.events)-1]
	if ev["type"] != assistantwire.InteractiveTerminalsEvent {
		t.Fatalf("event type = %v", ev["type"])
	}
	return ev["terminals"].([]Terminal)
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.events)
}

func newDomain(full bool) (*Domain, *recorder) {
	rec := &recorder{routes: map[string]http.HandlerFunc{}}
	d := New(Dependencies{
		MachineName: func(id string) string { return map[string]string{"laptop": "Example laptop"}[id] },
		TodoOf: func(_ context.Context, machine, session string) (string, string) {
			if machine == "laptop" && session == "worker" {
				return "td-1", "Ship the release"
			}
			return "", ""
		},
		Event:  rec.event,
		Handle: rec.handle,
		Full:   func(*http.Request) bool { return full },
	})
	return d, rec
}

func row(session, status string, terminal *proto.InteractiveTerminal) proto.Session {
	s := proto.Session{SessionID: session, Title: "Worker " + session, Status: status}
	if terminal != nil {
		s.Facets = &proto.SessionFacets{InteractiveTerminal: terminal}
	}
	return s
}

func tty(id string, at time.Time) *proto.InteractiveTerminal {
	return &proto.InteractiveTerminal{ID: id, PaneID: "w1:p9", Command: "/usr/bin/vpn", Title: "Sign in to the VPN",
		PromptHint: "one-time code", StartedAt: at}
}

func TestListedPublishesATerminalWithItsSessionTodoAndLink(t *testing.T) {
	t.Parallel()
	d, rec := newDomain(true)
	ctx := context.Background()
	d.Listed(ctx, "laptop", []proto.Session{row("worker", proto.StatusBlocked, tty("run-1", started)), row("quiet", proto.StatusIdle, nil)})
	got := rec.last(t)
	want := Terminal{ID: "run-1", MachineID: "laptop", MachineName: "Example laptop", SessionID: "worker", SessionTitle: "Worker worker",
		TodoID: "td-1", TodoTitle: "Ship the release", Title: "Sign in to the VPN", Hint: "one-time code", Waiting: true,
		StartedAt: started, TerminalURL: "/s/laptop/worker?view=term"}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("terminals = %+v, want %+v", got, want)
	}
	if list := d.List(); len(list) != 1 || list[0] != want {
		t.Fatalf("List = %+v", list)
	}
}

func TestAnUnchangedListSendsNothingAndAnEndedCommandClearsIt(t *testing.T) {
	t.Parallel()
	d, rec := newDomain(true)
	ctx := context.Background()
	running := []proto.Session{row("worker", proto.StatusWorking, tty("run-1", started))}
	d.Listed(ctx, "laptop", running)
	d.Listed(ctx, "laptop", running)
	if rec.count() != 1 {
		t.Fatalf("events = %d, want 1 for an unchanged list", rec.count())
	}
	if got := rec.last(t); got[0].Waiting {
		t.Fatal("a command with no prompt read yet is not waiting")
	}
	// the prompt appears: the same terminal, now waiting
	d.Listed(ctx, "laptop", []proto.Session{row("worker", proto.StatusBlocked, tty("run-1", started))})
	if got := rec.last(t); rec.count() != 2 || !got[0].Waiting {
		t.Fatalf("events = %d, last = %+v", rec.count(), got)
	}
	// the command exits: the node drops the facet, and the list is sent empty
	d.Listed(ctx, "laptop", []proto.Session{row("worker", proto.StatusWorking, nil)})
	if got := rec.last(t); rec.count() != 3 || len(got) != 0 || got == nil {
		t.Fatalf("after exit: events = %d, last = %#v", rec.count(), got)
	}
	if len(d.List()) != 0 {
		t.Fatal("the ended terminal is still listed")
	}
}

func TestEveryComputerIsListedOldestFirstAndOfflineOrArchivedRowsAreNot(t *testing.T) {
	t.Parallel()
	d, rec := newDomain(true)
	ctx := context.Background()
	d.Listed(ctx, "studio", []proto.Session{row("b", proto.StatusBlocked, tty("run-b", started.Add(time.Minute)))})
	archived := row("old", proto.StatusBlocked, tty("run-old", started))
	archived.Archived = true
	d.Listed(ctx, "laptop", []proto.Session{
		row("a", proto.StatusBlocked, tty("run-a", started)),
		row("gone", proto.StatusOffline, tty("run-gone", started)),
		archived,
		row("empty", proto.StatusBlocked, &proto.InteractiveTerminal{}),
		row("unreached", proto.StatusUnknown, tty("run-unknown", started)),
	})
	got := rec.last(t)
	if len(got) != 2 || got[0].ID != "run-a" || got[1].ID != "run-b" || got[1].MachineName != "studio" {
		t.Fatalf("terminals = %+v", got)
	}
	// another computer's list leaves this one's terminals alone
	d.Listed(ctx, "studio", nil)
	if got := rec.last(t); len(got) != 1 || got[0].ID != "run-a" {
		t.Fatalf("after the studio's list emptied: %+v", got)
	}
}

func TestDetachedClearsThatComputerAtOnceAndSaysSo(t *testing.T) {
	t.Parallel()
	d, rec := newDomain(true)
	ctx := context.Background()
	d.Listed(ctx, "laptop", []proto.Session{row("worker", proto.StatusBlocked, tty("run-1", started))})
	d.Listed(ctx, "studio", []proto.Session{row("b", proto.StatusBlocked, tty("run-b", started.Add(time.Minute)))})
	d.Detached(ctx, "laptop")
	if got := rec.last(t); len(got) != 1 || got[0].ID != "run-b" {
		t.Fatalf("after the laptop left: %+v", got)
	}
	n := rec.count()
	d.Detached(ctx, "laptop") // gone already: nothing more to say
	if rec.count() != n {
		t.Fatal("a second detach sent the same list again")
	}
}

func TestSupervisionGivesTheTaskOrWorkersTerminalsWithAFullLinkAndNoInput(t *testing.T) {
	t.Parallel()
	d, _ := newDomain(true)
	ctx := context.Background()
	d.Listed(ctx, "laptop", []proto.Session{row("worker", proto.StatusBlocked, tty("run-1", started)),
		row("other", proto.StatusWorking, tty("run-2", started.Add(time.Second)))})
	want := prompts.SuperviseTerminal{Title: "Sign in to the VPN", Hint: "one-time code", Machine: "Example laptop", Session: "worker",
		Waiting: true, URL: "https://hub.example.com/s/laptop/worker?view=term"}
	if got := d.Supervision("https://hub.example.com/", "td-1", "", ""); len(got) != 1 || got[0] != want {
		t.Fatalf("by to-do: %+v", got)
	}
	// a worker's own message finds it by its session, with no to-do
	if got := d.Supervision("https://hub.example.com", "", "laptop", "other"); len(got) != 1 || got[0].Session != "other" || got[0].Waiting {
		t.Fatalf("by session: %+v", got)
	}
	// no web address configured: the path, which the apps open on the hub they use
	if got := d.Supervision("", "td-1", "", ""); len(got) != 1 || got[0].URL != "/s/laptop/worker?view=term" {
		t.Fatalf("no web address: %+v", got)
	}
	for _, miss := range [][3]string{{"td-other", "", ""}, {"", "studio", "worker"}, {"", "", ""}} {
		if got := d.Supervision("https://hub.example.com", miss[0], miss[1], miss[2]); len(got) != 0 {
			t.Fatalf("%v matched %+v", miss, got)
		}
	}
	var none *Domain
	if got := none.Supervision("https://hub.example.com", "td-1", "laptop", "worker"); len(got) != 0 {
		t.Fatalf("a nil domain: %+v", got)
	}
}

func TestTitleFallsBackToTheCommand(t *testing.T) {
	t.Parallel()
	d, rec := newDomain(true)
	d.Listed(context.Background(), "laptop", []proto.Session{row("worker", proto.StatusBlocked,
		&proto.InteractiveTerminal{ID: "run-1", Command: "sudo", StartedAt: started})})
	if got := rec.last(t); got[0].Title != "sudo" || got[0].Hint != "" {
		t.Fatalf("terminal = %+v", got[0])
	}
}

func TestConcurrentListsKeepOneConsistentList(t *testing.T) {
	t.Parallel()
	d, _ := newDomain(true)
	ctx := context.Background()
	var wg sync.WaitGroup
	for _, machine := range []string{"m1", "m2", "m3", "m4"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 50 {
				rows := []proto.Session{row("s", proto.StatusBlocked, tty(machine, started))}
				if i%2 == 1 {
					rows = nil
				}
				d.Listed(ctx, machine, rows)
				_ = d.List()
			}
		}()
	}
	wg.Wait()
	if n := len(d.List()); n != 0 {
		t.Fatalf("every computer ended with no terminal, list has %d", n)
	}
}

func TestTheRouteAnswersTheListToFullDevicesOnly(t *testing.T) {
	t.Parallel()
	for _, full := range []bool{true, false} {
		d, rec := newDomain(full)
		d.Listed(context.Background(), "laptop", []proto.Session{row("worker", proto.StatusBlocked, tty("run-1", started))})
		route := rec.routes["GET /api/v1/interactive-terminals"]
		if route == nil {
			t.Fatal("New did not add the route")
		}
		w := httptest.NewRecorder()
		route(w, httptest.NewRequest(http.MethodGet, "/api/v1/interactive-terminals", nil))
		if !full {
			if w.Code != http.StatusForbidden {
				t.Fatalf("a scoped device got %d", w.Code)
			}
			continue
		}
		var body struct {
			Terminals []Terminal `json:"terminals"`
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &body) != nil || len(body.Terminals) != 1 ||
			body.Terminals[0].TerminalURL != "/s/laptop/worker?view=term" || body.Terminals[0].Hint != "one-time code" {
			t.Fatalf("GET = %d %s", w.Code, w.Body.String())
		}
	}
}

func TestNewWithoutHandleOrNamesStillLists(t *testing.T) {
	t.Parallel()
	var none *Domain
	none.Listed(context.Background(), "laptop", []proto.Session{row("worker", proto.StatusBlocked, tty("run-1", started))})
	if got := none.List(); got == nil || len(got) != 0 {
		t.Fatalf("a nil domain lists %v", got)
	}
	d := New(Dependencies{})
	d.Listed(context.Background(), "laptop", []proto.Session{row("worker", proto.StatusBlocked, tty("run-1", started))})
	if got := d.List(); len(got) != 1 || got[0].MachineName != "laptop" || got[0].TodoID != "" {
		t.Fatalf("List = %+v", got)
	}
}

type announcer map[string]bool

func (a announcer) NodeAnnounced(machine, capability string) bool { return a[machine+"/"+capability] }

func TestBindKeysBindsTheRunAndRefusesAnOlderNode(t *testing.T) {
	t.Parallel()
	nodes := announcer{"laptop/" + nodeproto.InteractiveTerminalKeys: true, "laptop/" + nodeproto.InteractiveTerminalControl: true,
		"old/" + nodeproto.InteractiveTerminalKeys: true}
	params := map[string]any{"session_id": "worker"}
	if err := BindKeys(params, "laptop", "", "", nodes); err != nil || len(params) != 1 {
		t.Fatalf("another screen card: %v %v", err, params)
	}
	if err := BindKeys(params, "laptop", "run-1", "", nodes); err != nil || params["interactive_terminal_id"] != "run-1" {
		t.Fatalf("typing: %v %v", err, params)
	}
	if err := BindKeys(params, "laptop", "run-1", proto.TerminateInteractiveTerminal, nodes); err != nil || params["action"] != proto.TerminateInteractiveTerminal {
		t.Fatalf("terminate: %v %v", err, params)
	}
	var re *rpc.Error
	if err := BindKeys(map[string]any{}, "old", "run-1", proto.TerminateInteractiveTerminal, nodes); !errors.As(err, &re) || re.Code != "node_outdated" {
		t.Fatalf("an older node's terminate: %v", err)
	}
	if err := BindKeys(map[string]any{}, "laptop", "run-1", "", struct{}{}); !errors.As(err, &re) || re.Code != "node_outdated" {
		t.Fatalf("devices that cannot say: %v", err)
	}
}
