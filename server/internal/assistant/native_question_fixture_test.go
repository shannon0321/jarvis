package assistant

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	askUserArgs = `{"questions":[{"question":"Push it to beta?","options":[{"label":"Yes"},{"label":"No"}]}]}`
	testChat    = "oc_test"
	testThread  = "omt_test"
)

func testNativeQuestion(t *testing.T, machine, session, title, args string) proto.Interaction {
	t.Helper()
	var input struct {
		Questions    []proto.Question `json:"questions"`
		DefaultAfter string           `json:"default_after"`
		Reversible   *bool            `json:"reversible"`
	}
	if err := json.Unmarshal([]byte(args), &input); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	ix := proto.Interaction{ID: "ix_" + randomHex(8), MachineID: machine, SessionID: session, SessionTitle: title,
		Kind: proto.IxQuestion, ToolName: "AskUserQuestion", CanCancel: true, CreatedAt: now, ExpiresAt: now.Add(2 * time.Hour),
		Questions: input.Questions, Reversible: input.Reversible}
	if input.DefaultAfter != "" {
		d, err := time.ParseDuration(input.DefaultAfter)
		if err != nil {
			t.Fatal(err)
		}
		deadline := now.Add(d)
		ix.Deadline = &deadline
	}
	return ix
}

func waitForTestNativeQuestion(t *testing.T, ctx context.Context, s *Service, ix proto.Interaction) <-chan proto.Resolution {
	t.Helper()
	ctx, cancel := context.WithCancel(ownerTurnCtx(ctx))
	t.Cleanup(cancel)
	done := make(chan proto.Resolution, 1)
	go func() {
		result, err := s.nativeQuestion(ctx, ix)
		if err != nil {
			t.Errorf("native question: %v", err)
		}
		done <- result
	}()
	waitFor(t, "the native question waiting for its answer", func() bool {
		s.fleet.mu.Lock()
		defer s.fleet.mu.Unlock()
		p := s.fleet.interactions[ix.ID]
		return p != nil && p.release != nil
	})
	return done
}

// nudgeRig is a manager with one computer "mac" and the agent "s1", plus a clock the tests move.
type nudgeRig struct {
	t   *testing.T
	f   *fakeHub
	d   *fleetDevs
	st  *memStore
	s   *Service
	now time.Time

	mu         sync.Mutex
	quiet      bool
	onSessions func()
}

func newNudgeRig(t *testing.T) *nudgeRig {
	t.Helper()
	r := &nudgeRig{t: t, f: newFakeHub(), d: newFleetDevs(), st: &memStore{}, now: time.Unix(1_800_000_000, 0).UTC()}
	r.d.add("mac", "Mac")
	r.d.setSessions("mac", []proto.Session{{SessionID: "s1", Title: "release"}})
	r.f.answerApp(AppNotify, NotifyQuietGet, func(json.RawMessage) (any, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		return map[string]bool{"quiet": r.quiet}, nil
	})
	r.s = r.service()
	return r
}

type hookDevs struct {
	*fleetDevs
	r *nudgeRig
}

func (h hookDevs) Sessions(id string) ([]proto.Session, bool) {
	if f := h.r.onSessions; f != nil {
		h.r.onSessions = nil
		f()
	}
	return h.fleetDevs.Sessions(id)
}

func (h hookDevs) SessionsWhere(id string, keep func(*proto.Session) bool) ([]proto.Session, bool) {
	list, ok := h.Sessions(id)
	return keptWhere(list, keep), ok
}

func (r *nudgeRig) service() *Service {
	s := withSettings(r.t, r.f, New(Options{Hub: r.f, Store: func() Store { return r.st }, Logf: testLogf(r.t), Devices: hookDevs{r.d, r}}))
	s.fleet.interactions = map[string]*pending{}
	return s
}

// askRig persists interaction history on top of nudgeRig.
type askRig struct {
	*nudgeRig
	s   *Service
	mem *fleetMem
}

func newAskRig(t *testing.T) *askRig {
	t.Helper()
	r := newNudgeRig(t)
	mem := newFleetMem()
	s := withSettings(t, r.f, New(Options{Hub: r.f, Store: func() Store { return mem }, Logf: testLogf(t), Devices: hookDevs{r.d, r}}))
	return &askRig{nudgeRig: r, s: s, mem: mem}
}

func (a *askRig) ask(t *testing.T) (proto.Interaction, <-chan proto.Resolution) {
	t.Helper()
	ix := testNativeQuestion(t, "mac", "s1", "", askUserArgs)
	done := waitForTestNativeQuestion(t, t.Context(), a.s, ix)
	return ix, done
}

// threadEnv is a test service on a fake hub with the assistant's machine "server" (main conversation m1, another
// conversation c1x1x1) and a machine "box" with one agent (agent01).
type threadEnv struct {
	*todoEnv
}

func newThreadEnv(t *testing.T, st Store) *threadEnv {
	t.Helper()
	e := &threadEnv{todoEnv: newTodoEnv(t, st)}
	setSettings(t, e.s, func(v *Settings) { v.MachineID, v.Main = "server", "m1" })
	e.sessions("server", proto.Session{SessionID: "m1", Assistant: true}, proto.Session{SessionID: "c1x1x1", Assistant: true})
	e.sessions("box", proto.Session{SessionID: "agent01", Title: "修发版"})
	return e
}

type handoff struct{ machine, session, text string }
