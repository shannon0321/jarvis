package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// The Agents business (agents_*.go): the triage of a stopped turn, what the manager does about
// it, its cards and their answers, the switches. The hub's machine "box" is the fake's; what the hub shows of it is
// the hub's tests' (hub/agents_link_test.go).

// workStarted is workStartedObserved for a turn that just began.
func (s *Service) workStarted(ctx context.Context, machine, sid string, now time.Time) {
	s.workStartedObserved(ctx, machine, sid, now, true)
}

// The unit tests read the snapshot right after a change.
func init() { workPublishDelay = 0 }

func workService(t *testing.T) (*Service, *fakeHub) {
	t.Helper()
	f := newFakeHub()
	f.sessions["box"] = nil
	s := newTestService(t, f)
	s.work.switches = &TriageSwitches{Enabled: true, AutoContinue: true, Wake: true, Decide: true}
	return s, f
}

const namedCIWait = `{"phase":"blocked","on":"external","line":"Waiting for CI","wait":{"what":"CI completes","then":"Run tests","check_minutes":2}}`

var turnEnd = time.Date(2026, 1, 2, 9, 0, 0, 0, time.UTC)

// stopped is a session as the hub lists it once its turn ended unseen.
func stopped(id, last string) proto.Session {
	return proto.Session{SessionID: id, Title: "修登录", Cwd: "/code/app", Status: proto.StatusDone, State: proto.StateUnread,
		UpdatedAt: turnEnd, LastText: last}
}

// apiErrorTurn is stopped with the model API error its turn ended in (the hub's turn_error).
func apiErrorTurn(id, errText string) proto.Session {
	c := stopped(id, errText)
	c.TurnError = errText
	return c
}

func entryOf(t *testing.T, s *Service, sid string) managerstore.SessionWork {
	t.Helper()
	e, ok := s.workEntry([2]string{"box", sid})
	if !ok {
		t.Fatalf("no work entry for %s", sid)
	}
	return e
}

// triage triages sid's turn on box as the hub lists it now.
func triage(t *testing.T, s *Service, sid string) {
	t.Helper()
	ctx := context.Background()
	v := s.newWorkView(ctx)
	c, ok := v.session("box", sid)
	if !ok {
		t.Fatalf("no session %s", sid)
	}
	s.triageTurn(ctx, v, "box", c)
}

// sentToAgents are the session.send the manager made, as "session: text".
func (f *fakeHub) sentToAgents() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, p := range f.agentSent {
		out = append(out, p["session_id"].(string)+": "+p["text"].(string))
	}
	return out
}

// answerCard is the user's answer to card id (manager.action).
func answerCard(t *testing.T, s *Service, id string, r proto.Resolution) {
	t.Helper()
	raw, _ := json.Marshal(r)
	if _, err := s.Action(context.Background(), Action{Op: "answer", InteractionID: id, Answer: raw}); err != nil {
		t.Fatal(err)
	}
}

// serveAs is an app's request as the hub relays it, from a device with role ("" a full one).
func serveAs(s *Service, role, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if role != "" {
		r.Header.Set(RoleHeader, role)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func serve(s *Service, method, path, body string) *httptest.ResponseRecorder {
	return serveAs(s, "", method, path, body)
}

func reportOf(t *testing.T, s *Service, sid string) (proto.WorkState, bool) {
	t.Helper()
	r := s.workReport(context.Background())
	if r == nil {
		t.Fatal("no report")
	}
	for _, w := range r.Sessions {
		if w.SessionID == sid {
			return w.Work, true
		}
	}
	return proto.WorkState{}, false
}

func TestTransientErrors(t *testing.T) {
	for text, want := range map[string]bool{
		"API Error: 503 no eligible upstream account":                                             true,
		"API Error: 529 {\"type\":\"overloaded_error\"}":                                          true,
		"API Error: Connection error.":                                                            true,
		"API Error: Request timed out.":                                                           true,
		"API Error: 429 rate limit exceeded":                                                      true,
		"API Error: Can't reach the API server — check your internet or DNS (ENOTFOUND)":          true,
		"API Error: Can't reach the API server — check your internet or DNS (EAI_AGAIN)":          true,
		"API Error: Can't reach the API server — check your internet or DNS (FailedToOpenSocket)": true,
		"API Error: The API is temporarily unavailable":                                           true,
		"API Error: No response from API (waited 5m)":                                             true,
		"API Error: Unable to connect to API (ECONNREFUSED)":                                      true,
		"API Error: Unable to connect to API: SSL certificate verification failed. See https://docs.claude.com/en/docs/claude-code/network-config": false,
		"Failed to authenticate. API Error: 401 invalid x-api-key":                                                                                 false,
		"OAuth token has expired. Please obtain a new token":                                                                                       false,
		"Invalid API key · Please run /login":                                                                                                      false,
		"There's an issue with the selected model (x). It may not exist":                                                                           false,
		// #3208: what a "Continue" can fix, and what it cannot.
		"API Error: Connection lost mid-response": true,
		"API Error: 502 Bad Gateway":              true,
		"API Error: 504 Gateway Timeout":          true,
		"API Error: 500 {\"type\":\"error\",\"error\":{\"type\":\"api_error\",\"message\":\"Internal server error\"}}": true,
		"API Error: read ECONNRESET":                         true,
		"API Error: connect ECONNREFUSED 127.0.0.1:443":      true,
		"API Error: upstream request timed out after 4000ms": true,
		"API Error: 400 {\"type\":\"error\",\"error\":{\"type\":\"invalid_request_error\",\"message\":\"bad\"}}": false,
		"API Error: 400 upstream rejected the request":                                                           false,
		"Prompt is too long": false,
		"API Error: input exceeds the context window of this model": false,
		"API Error: 403 {\"error\":\"forbidden\"} from upstream":    false,
		"API Error: Request was aborted.":                           false,
	} {
		if got := transientError(text); got != want {
			t.Errorf("transientError(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestTriageRules(t *testing.T) {
	ask := proto.Session{Status: proto.StatusDone, PendingInteractions: 1}
	if _, _, skip := triageRules(ask, time.UTC, ""); !skip {
		t.Fatal("a session asking on its own card is not triaged")
	}
	w, by, _ := triageRules(proto.Session{Status: proto.StatusDone, TurnError: "API Error: 503 upstream"}, time.UTC, "")
	if w == nil || w.On != proto.WaitTransient || by != "rule" {
		t.Fatalf("transient: %+v %s", w, by)
	}
	w, _, _ = triageRules(proto.Session{Status: proto.StatusDone, TurnError: "OAuth token has expired"}, time.UTC, "")
	if w == nil || w.On != proto.WaitUser || len(w.Questions) != 1 {
		t.Fatalf("sign-in: %+v", w)
	}
	w, _, _ = triageRules(proto.Session{Status: proto.StatusDone, Background: []proto.BackgroundTask{{}}}, time.UTC, "")
	if w == nil || w.On != proto.WaitExternal || w.Wait != "" {
		t.Fatalf("background: %+v", w)
	}
	w, _, _ = triageRules(proto.Session{Status: proto.StatusDone, Loop: &proto.LoopInfo{Kind: "wakeup"}}, time.UTC, "")
	if w == nil || w.On != proto.WaitExternal {
		t.Fatalf("loop: %+v", w)
	}
	if w, _, skip := triageRules(proto.Session{Status: proto.StatusDone, LastText: "改好了"}, time.UTC, ""); w != nil || skip {
		t.Fatalf("plain answer goes to the model: %+v", w)
	}
}

// codexFailedTurn is a Codex turn the model service failed, as the hub lists it (#2185): its last words are from before
// the error, which the node reported with Codex's kind.
func codexFailedTurn(id, errText, kind string) proto.Session {
	c := stopped(id, "我先跑一下测试")
	c.Agent, c.TurnError, c.TurnErrorKind = "codex", errText, kind
	return c
}

// The kind the agent's record gives decides over the words: Codex says what failed (#2185).
func TestTriageRulesCodexTurnError(t *testing.T) {
	for _, tc := range []struct {
		text, kind, on string
	}{
		{"Selected model is at capacity. Please try a different model.", proto.TurnErrorTransient, proto.WaitTransient},
		{"unexpected status 503 Service Unavailable: upstream overloaded", proto.TurnErrorTransient, proto.WaitTransient},
		{"stream error: upstream overloaded", proto.TurnErrorUser, proto.WaitUser},
		{"You've hit your usage limit.", proto.TurnErrorUser, proto.WaitUser},
		{"unexpected status 503 Service Unavailable", "", proto.WaitTransient}, // no kind: the words
		{"unexpected status 401 Unauthorized", "", proto.WaitUser},
	} {
		w, by, skip := triageRules(codexFailedTurn("s1", tc.text, tc.kind), time.UTC, "")
		if skip || w == nil || w.Phase != proto.WorkBlocked || w.On != tc.on || by != "rule" {
			t.Errorf("%q (%s): %+v %s", tc.text, tc.kind, w, by)
		}
	}
}

func seedWorkCard(t *testing.T, s *Service, c proto.Session, line string, qs []proto.Question) string {
	t.Helper()
	w := proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitUser, Line: line, TurnAt: c.UpdatedAt, Questions: qs}
	id := s.openCard("box", c, w)
	w.InteractionID = id
	s.putWork(context.Background(), managerstore.SessionWork{MachineID: "box", SessionID: c.SessionID, TurnAt: c.UpdatedAt, InteractionID: id, Work: w})
	return id
}

func seedWorkWake(t *testing.T, s *Service, c proto.Session, line, wait, then string, after time.Duration) {
	t.Helper()
	at := time.Now().Add(after).UTC()
	w := proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitExternal, Line: line, Wait: wait, Then: then, Every: 5, TurnAt: c.UpdatedAt, WakeAt: &at}
	s.putWork(context.Background(), managerstore.SessionWork{MachineID: "box", SessionID: c.SessionID, TurnAt: c.UpdatedAt, WakeAt: &at, Work: w})
}

// Whatever the user did meanwhile wins: the manager sends nothing once the session moved on.
func TestWorkGuardYieldsToTheUser(t *testing.T) {
	for name, change := range map[string]func(*proto.Session){
		"working":       func(c *proto.Session) { c.Status = proto.StatusWorking },
		"new turn":      func(c *proto.Session) { c.UpdatedAt = c.UpdatedAt.Add(time.Minute) },
		"queued input":  func(c *proto.Session) { c.Queued = []string{"先别动"} },
		"seen in herdr": func(c *proto.Session) { c.Status = proto.StatusIdle },
	} {
		t.Run(name, func(t *testing.T) {
			s, f := workService(t)
			c := stopped("s1", "Waiting for CI")
			f.setSessions("box", c)
			seedWorkWake(t, s, c, "Waiting for CI", "CI", "Check results", 5*time.Minute)
			change(&c)
			f.setSessions("box", c)
			s.workTick(context.Background(), time.Now().Add(6*time.Minute))
			if got := f.sentToAgents(); len(got) != 0 {
				t.Fatalf("sent %v", got)
			}
			if e := entryOf(t, s, "s1"); e.WakeAt != nil && name != "working" {
				t.Fatalf("wake left: %+v", e)
			}
		})
	}
}

func TestWakeAfterBackoff(t *testing.T) {
	if wakeAfter(5, 0) != 5*time.Minute || wakeAfter(5, 2) != 20*time.Minute || wakeAfter(5, 5) != time.Hour ||
		wakeAfter(0, 0) != 10*time.Minute || wakeAfter(120, 3) != 2*time.Hour {
		t.Fatal("wakeAfter")
	}
}

// A card's answer goes back to the agent; going on without it withdraws it; a muted session gets none from triageRules.
func TestDecisionCard(t *testing.T) {
	s, f := workService(t)
	c1 := stopped("s1", "用哪个方案？要不要推到 beta？")
	f.setSessions("box", c1)
	seedWorkCard(t, s, c1, "等你选方案", []proto.Question{
		{Question: "用哪个方案？", Header: "方案", Options: []proto.QuestionOption{{Label: "用 D4", Description: "推荐"}, {Label: "用 D2"}}},
		{Question: "要不要推到 beta？", Options: []proto.QuestionOption{{Label: "推"}, {Label: "先不推"}}},
	})
	cards := s.workCards()
	if len(cards) != 1 || len(cards[0].Questions) != 2 || cards[0].Questions[0].Options[0].Label != "用 D4" ||
		cards[0].SessionTitle != "修登录" || cards[0].Summary != "等你选方案" || !cards[0].ExpiresAt.Equal(turnEnd.Add(workCardTTL)) {
		t.Fatalf("cards %+v", cards)
	}
	if w, _ := reportOf(t, s, "s1"); w.InteractionID != cards[0].ID || w.Line != "等你选方案" {
		t.Fatalf("report %+v", w)
	}
	answerCard(t, s, cards[0].ID, proto.Resolution{Answers: map[string]string{"用哪个方案？": "用 D4", "要不要推到 beta？": "先不推"}})
	got := f.sentToAgents()
	if len(got) != 1 || !strings.Contains(got[0], "用哪个方案？ → 用 D4") || !strings.Contains(got[0], "先不推") {
		t.Fatalf("sent %v", got)
	}
	if e := entryOf(t, s, "s1"); e.InteractionID != "" || len(s.workCards()) != 0 {
		t.Fatalf("after the answer: %+v", e)
	}
	// Another answer to it (delivered twice) is none of the cards' any more: it goes to the questions, which have none.
	if _, err := s.Action(context.Background(), Action{Op: "answer", InteractionID: cards[0].ID}); err == nil {
		t.Fatal("a second answer was taken")
	}

	// Another turn asks; the user answers in the terminal instead: the card goes.
	c2 := stopped("s2", "用哪个方案？要不要推到 beta？")
	f.setSessions("box", stopped("s1", "x"), c2)
	seedWorkCard(t, s, c2, "等你选方案", []proto.Question{{Question: "用哪个方案？", Options: []proto.QuestionOption{{Label: "用 D4"}, {Label: "用 D2"}}}})
	if len(s.workCards()) != 1 {
		t.Fatal("no card for s2")
	}
	s.workStarted(context.Background(), "box", "s2", time.Now())
	if len(s.workCards()) != 0 {
		t.Fatal("card not withdrawn when the agent went on")
	}

	f.muted = map[string][]string{"box": {"s3"}}
	c3 := apiErrorTurn("s3", "OAuth token has expired")
	f.setSessions("box", c3)
	triage(t, s, "s3")
	if e := entryOf(t, s, "s3"); e.Work.On != proto.WaitUser || e.InteractionID != "" || len(s.workCards()) != 0 {
		t.Fatalf("muted: %+v", e)
	}
}

func TestTriageTurnRuleOnlyMakesZeroModelCalls(t *testing.T) {
	s, f := workService(t)
	f.setSessions("box", stopped("s1", "改好了，还有什么需要吗？"))
	triage(t, s, "s1")
	if _, ok := reportOf(t, s, "s1"); ok {
		t.Fatal("plain stopped turn should not create a model work entry")
	}
	if len(f.modelCalls()) != 0 {
		t.Fatalf("expected 0 model calls, got %d", len(f.modelCalls()))
	}
}

func TestTriageOff(t *testing.T) {
	s, f := workService(t)
	s.work.switches = &TriageSwitches{TransientRetry: new(false)}
	f.setSessions("box", apiErrorTurn("s1", "API Error: 503 upstream"))
	s.workTurnEnded(context.Background(), "box", "s1")
	if _, ok := s.workEntry([2]string{"box", "s1"}); ok {
		t.Fatal("triaged while off")
	}
	if r := s.workReport(context.Background()); r == nil || r.On || len(r.Sessions) != 0 {
		t.Fatalf("report while off: %+v", r)
	}
}

// Off until the user turns it on; turning a part off stops what it had going.
func TestTriageSwitches(t *testing.T) {
	if sw := newTestService(t, newFakeHub()).triageSwitches(context.Background()); sw.Enabled || sw.AutoContinue || sw.Wake || sw.TransientRetry == nil || *sw.TransientRetry {
		t.Fatalf("default %+v, want all off", sw)
	}
	on := true
	f := newFakeHub()
	f.hello.Agents.Triage.Enabled = &on
	if sw := newTestService(t, f).triageSwitches(context.Background()); !sw.Enabled || sw.Decide {
		t.Fatalf("hub.json's default %+v", sw)
	}
	s, f := workService(t)
	c1 := apiErrorTurn("s1", "OAuth token has expired")
	c2 := apiErrorTurn("s2", "API Error: 503 upstream")
	f.setSessions("box", c1, c2)
	triage(t, s, "s1")
	triage(t, s, "s2")
	if len(s.workCards()) != 0 || entryOf(t, s, "s2").WakeAt != nil {
		t.Fatal("setup")
	}
	ctx := context.Background()
	if err := s.putTriageSwitches(ctx, TriageSwitches{Enabled: true, Wake: true, TransientRetry: new(false)}); err != nil {
		t.Fatal(err)
	}
	if len(s.workCards()) != 0 || entryOf(t, s, "s1").InteractionID != "" {
		t.Fatal("card stayed with decide off")
	}
	if entryOf(t, s, "s2").WakeAt != nil {
		t.Fatal("retry stayed with transient_retry off")
	}
	s.workTick(ctx, time.Now().Add(time.Hour))
	if got := f.sentToAgents(); len(got) != 0 {
		t.Fatalf("sent %v", got)
	}
	if snap := f.lastSnapshot(); snap.Work == nil || !snap.Work.On || len(snap.Interactions) != 0 {
		t.Fatalf("the hub was not told: %+v", snap.Work)
	}
	// The routes: GET says them, PUT from an answer-only device is refused.
	w := serve(s, "GET", "/api/v1/agents/triage", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"wake":true`) {
		t.Fatalf("GET %d %s", w.Code, w.Body)
	}
	if w := serveAs(s, "answer", "PUT", "/api/v1/agents/triage", `{"enabled":false}`); w.Code != 403 {
		t.Fatalf("answer-only PUT %d", w.Code)
	}
}

func TestGoldenAgentTriage(t *testing.T) {
	golden(t, "agent_wake.timer", renderWake(agentWake{Attempt: 2, Wait: "部署跑完", Then: "跑线上测试"}))
	golden(t, "agent_wake.agent", renderWake(agentWake{Attempt: 1, Wait: "合 PR 那个做完", Then: "rebase", Agent: "合 PR", AgentLine: "合好了"}))
	golden(t, "agent_wake.approved", renderWake(agentWake{Attempt: 1, Wait: "CI 通过", Then: "push 到 beta", Approved: "push 到 beta"}))
	golden(t, "agent_answer", renderAnswer([]agentAnswerItem{{"用哪个方案？", "用 D4"}, {"要不要推到 beta？", "先不推"}}, ""))
}

// workMemStore is a store with session_work and its events in memory, as Postgres keeps them.
type workMemStore struct {
	memStore
	wmu    sync.Mutex
	rows   map[[2]string]managerstore.SessionWork
	events []managerstore.WorkEvent
	// eventLag makes each event insert take this long, as a database round trip does (the service writes them
	// in the background, #4179).
	eventLag time.Duration
}

func (m *workMemStore) PutSessionWork(_ context.Context, w managerstore.SessionWork) error {
	m.wmu.Lock()
	defer m.wmu.Unlock()
	if m.rows == nil {
		m.rows = map[[2]string]managerstore.SessionWork{}
	}
	m.rows[[2]string{w.MachineID, w.SessionID}] = w
	return nil
}

func (m *workMemStore) SessionWorks(_ context.Context, since time.Time) ([]managerstore.SessionWork, error) {
	m.wmu.Lock()
	defer m.wmu.Unlock()
	var out []managerstore.SessionWork
	for _, w := range m.rows {
		if w.TurnAt.After(since) || w.WakeAt != nil && w.Work.On == proto.WaitTransient || w.Work.RetiredAt != nil && w.UpdatedAt.After(since) {
			out = append(out, w)
		}
	}
	return out, nil
}

func (m *workMemStore) PruneSessionWork(context.Context, time.Time) error { return nil }

func (m *workMemStore) AddWorkEvent(_ context.Context, e managerstore.WorkEvent) error {
	time.Sleep(m.eventLag)
	m.wmu.Lock()
	defer m.wmu.Unlock()
	m.events = append(m.events, e)
	return nil
}

func (m *workMemStore) WorkEvents(context.Context, time.Time) ([]managerstore.WorkEvent, error) {
	m.wmu.Lock()
	defer m.wmu.Unlock()
	return append([]managerstore.WorkEvent(nil), m.events...), nil
}

// The manager restarts: what it found and the cards it had out come back from the database (a card whose machine is
// not back yet once it is), the switches too; a card whose turn went on while it was away goes.
func TestWorkComesBackAfterARestart(t *testing.T) {
	f := newFakeHub()
	f.sessions["box"] = nil
	st := &workMemStore{eventLag: 20 * time.Millisecond}
	ctx := context.Background()
	s := newServiceOn(t, f, st)
	if err := s.putTriageSwitches(ctx, TriageSwitches{Enabled: true, Decide: true, Wake: true, AutoContinue: true}); err != nil {
		t.Fatal(err)
	}
	recent := time.Now().Add(-time.Minute).UTC().Truncate(time.Second)
	c1, c2 := apiErrorTurn("s1", "OAuth token has expired"), apiErrorTurn("s2", "OAuth token has expired")
	c1.UpdatedAt, c2.UpdatedAt = recent, recent
	f.setSessions("box", c1, c2)
	triage(t, s, "s1")
	triage(t, s, "s2")
	for _, c := range []proto.Session{c1, c2} {
		e := entryOf(t, s, c.SessionID)
		id := s.openCard("box", c, e.Work)
		e.InteractionID, e.Work.InteractionID = id, id
		s.putWork(ctx, e)
	}
	if len(s.workCards()) != 2 {
		t.Fatal("setup: two cards")
	}
	first := entryOf(t, s, "s1").InteractionID

	// Restarted while the machine is not back; what the old one recorded is in the database (its writes are async).
	s.waitWorkEvents()
	f.devices = []Device{{ID: "box", Name: "box", Online: false, Reachable: false}}
	s = newServiceOn(t, f, st)
	if sw := s.triageSwitches(ctx); !sw.Enabled || !sw.Decide {
		t.Fatalf("switches %+v", sw)
	}
	snap := s.snapshot(ctx)
	if snap.Work == nil || len(snap.Work.Sessions) != 2 || len(snap.Interactions) != 0 {
		t.Fatalf("read back with the machine away: %+v %+v", snap.Work, snap.Interactions)
	}
	if entryOf(t, s, "s1").InteractionID != first {
		t.Fatal("the card was forgotten while its machine was away")
	}
	// The machine is back; s2 went on meanwhile (its turn_started was missed).
	f.devices = nil
	c2.Status = proto.StatusWorking
	f.setSessions("box", c1, c2)
	s.workTick(ctx, time.Now())
	cards := s.workCards()
	if len(cards) != 1 || cards[0].ID != first || cards[0].SessionTitle != "修登录" {
		t.Fatalf("cards %+v", cards)
	}
	if e := entryOf(t, s, "s2"); e.InteractionID != "" {
		t.Fatalf("s2 kept its card: %+v", e)
	}
	q := cards[0].Questions[0].Question
	answerCard(t, s, first, proto.Resolution{Answers: map[string]string{q: "继续"}})
	if got := f.sentToAgents(); len(got) != 1 || !strings.Contains(got[0], "继续") {
		t.Fatalf("sent %v", got)
	}
	count := 0
	for _, event := range recentStoredWorkEvents(t, s) {
		if event.Kind == "triaged" && event.Detail["phase"] == "blocked" && event.Detail["on"] == "user" {
			count++
		}
	}
	if count != 2 {
		t.Fatalf("triaged blocked on user: %d events", count)
	}
}

// The hub restarted (and the node with it): a red-line card waiting for the user comes back under the same id, whatever
// the session looks like while its node is coming back — looked at (idle), still blocked on its own question, or not
// yet read (no time on it). Only a later turn or the agent working again ends it.
func TestRedLineCardSurvivesAHubRestart(t *testing.T) {
	f := newFakeHub()
	f.sessions["box"] = nil
	st := &workMemStore{}
	ctx := context.Background()
	s := newServiceOn(t, f, st)
	if err := s.putTriageSwitches(ctx, TriageSwitches{Enabled: true, Decide: true}); err != nil {
		t.Fatal(err)
	}
	recent := time.Now().Add(-time.Minute).UTC().Truncate(time.Second)
	c := stopped("s1", "先部署哪边？")
	c.UpdatedAt = recent
	f.setSessions("box", c)
	deployQ := []proto.Question{{Question: "先部署哪边？", Options: []proto.QuestionOption{{Label: "先部署后端"}, {Label: "先别部署"}}}}
	id := seedWorkCard(t, s, c, "等你定部署顺序", deployQ)
	if id == "" {
		t.Fatal("setup: no card")
	}
	s.waitWorkEvents()

	for _, back := range []struct {
		name string
		edit func(*proto.Session)
	}{
		{"looked at", func(c *proto.Session) { c.Status = proto.StatusIdle }},
		{"not read yet", func(c *proto.Session) { c.UpdatedAt = time.Time{} }},
		{"blocked", func(c *proto.Session) { c.Status = proto.StatusBlocked }},
	} {
		after := c
		back.edit(&after)
		f.setSessions("box", after)
		s = newServiceOn(t, f, st) // the hub has no card up: it restarted
		s.workTick(ctx, time.Now())
		if e := entryOf(t, s, "s1"); e.InteractionID != id {
			t.Fatalf("%s: the card was forgotten: %+v", back.name, e)
		}
	}
	// Its node has read the session again: the card is out, the same one, and its answer goes to the agent.
	f.setSessions("box", c)
	s = newServiceOn(t, f, st)
	s.workTick(ctx, time.Now())
	if cards := s.workCards(); len(cards) != 1 || cards[0].ID != id {
		t.Fatalf("cards %+v", cards)
	}
	answerCard(t, s, id, proto.Resolution{Answers: map[string]string{"先部署哪边？": "先别部署"}})
	if got := f.sentToAgents(); len(got) != 1 || !strings.Contains(got[0], "先别部署") {
		t.Fatalf("sent %v", got)
	}

	// A later turn ends a card read back after a restart.
	c.UpdatedAt = time.Now().UTC().Truncate(time.Second)
	f.setSessions("box", c)
	second := seedWorkCard(t, s, c, "再问一次", deployQ)
	if second == "" || second == id {
		t.Fatalf("setup: second card %q", second)
	}
	s.waitWorkEvents()
	later := c
	later.UpdatedAt = c.UpdatedAt.Add(time.Minute)
	f.setSessions("box", later)
	s = newServiceOn(t, f, st)
	s.workTick(ctx, time.Now())
	if e := entryOf(t, s, "s1"); e.InteractionID != "" {
		t.Fatalf("a card outlived its turn: %+v", e)
	}
}

// A pass that cannot read a machine's sessions decides nothing about them: a wake due then goes a minute later.
func TestWakeWaitsWhenTheHubCannotSay(t *testing.T) {
	s, f := workService(t)
	c := stopped("s1", "Waiting for CI.")
	f.setSessions("box", c)
	seedWorkWake(t, s, c, "Waiting for CI", "CI completes", "Run tests", 2*time.Minute)
	due := entryOf(t, s, "s1").WakeAt
	if due == nil {
		t.Fatal("expected the configured wait")
	}
	f.mu.Lock()
	f.devices = []Device{{ID: "box", Name: "box", Online: true, Reachable: true}}
	delete(f.sessions, "box") // sessions.list on it fails
	f.mu.Unlock()
	now := due.Add(time.Second)
	s.workTick(context.Background(), now)
	e := entryOf(t, s, "s1")
	if e.WakeAt == nil || !e.WakeAt.After(now) || len(f.sentToAgents()) != 0 {
		t.Fatalf("entry %+v, sent %v", e, f.sentToAgents())
	}
}

// The manager restarted: an answer the hub kept while it was away comes before it reported anything and still finds
// its card (the work is read back first); one for nothing it has is final (gone). A card the hub still has up stays
// up as it is, whatever the session looks like, as when the triage was the hub's.
func TestAnswerAfterARestart(t *testing.T) {
	f := newFakeHub()
	f.sessions["box"] = nil
	st := &workMemStore{}
	ctx := context.Background()
	s := newServiceOn(t, f, st)
	if err := s.putTriageSwitches(ctx, TriageSwitches{Enabled: true, Decide: true}); err != nil {
		t.Fatal(err)
	}
	recent := time.Now().Add(-time.Minute).UTC().Truncate(time.Second)
	c1, c2 := stopped("s1", "A 还是 B？"), stopped("s2", "A 还是 B？")
	c1.UpdatedAt, c2.UpdatedAt = recent, recent
	f.setSessions("box", c1, c2)
	abQ := []proto.Question{{Question: "A 还是 B？", Options: []proto.QuestionOption{{Label: "A"}, {Label: "B"}}}}
	one := seedWorkCard(t, s, c1, "选哪个", abQ)
	two := seedWorkCard(t, s, c2, "选哪个", abQ)

	// The hub still has s2's card up; s2 was looked at in herdr meanwhile (master kept such a card).
	f.hubCards = []proto.Interaction{s.workCards()[0], s.workCards()[1]}
	c2.Status = proto.StatusIdle
	f.setSessions("box", c1, c2)
	s = newServiceOn(t, f, st)
	answerCard(t, s, one, proto.Resolution{Answers: map[string]string{"A 还是 B？": "A"}})
	if got := f.sentToAgents(); len(got) != 1 || !strings.Contains(got[0], "A 还是 B？ → A") {
		t.Fatalf("sent %v", got)
	}
	if cards := s.workCards(); len(cards) != 1 || cards[0].ID != two {
		t.Fatalf("the card the hub has up went: %+v", cards)
	}
	raw, _ := json.Marshal(proto.Resolution{Answers: map[string]string{"A 还是 B？": "A"}})
	_, err := s.Action(ctx, Action{Op: "answer", InteractionID: one, Answer: raw})
	if re := (*rpc.Error)(nil); !errors.As(err, &re) || re.Code != CodeGone {
		t.Fatalf("a second answer: %v", err)
	}
	if _, err := s.Action(ctx, Action{Op: "answer", InteractionID: "ix_nothing"}); !errors.As(err, new(*rpc.Error)) {
		t.Fatalf("an answer to no question: %v", err)
	}
}

// The agent cannot be sent the answer (its machine just went away): the card goes up again, under a new id.
func TestAnswerThatDidNotGoPutsTheCardBack(t *testing.T) {
	s, f := workService(t)
	c := stopped("s1", "A 还是 B？")
	f.setSessions("box", c)
	first := seedWorkCard(t, s, c, "选哪个", []proto.Question{{Question: "A 还是 B？", Options: []proto.QuestionOption{{Label: "A"}, {Label: "B"}}}})
	f.failSend = errors.New("box: offline")
	answerCard(t, s, first, proto.Resolution{Answers: map[string]string{"A 还是 B？": "A"}})
	cards := s.workCards()
	if len(cards) != 1 || cards[0].ID == first || entryOf(t, s, "s1").InteractionID != cards[0].ID {
		t.Fatalf("cards %+v entry %+v", cards, entryOf(t, s, "s1"))
	}
	// The old card is gone while its replacement is up.
	raw, _ := json.Marshal(proto.Resolution{Answers: map[string]string{"A 还是 B？": "A"}})
	if _, err := s.Action(context.Background(), Action{Op: "answer", InteractionID: first, Answer: raw}); err == nil {
		t.Fatal("the old card could still be answered")
	} else if re := (*rpc.Error)(nil); !errors.As(err, &re) || re.Code != CodeGone {
		t.Fatalf("the old card: %v", err)
	}
	f.failSend = nil
	answerCard(t, s, cards[0].ID, proto.Resolution{Answers: map[string]string{"A 还是 B？": "A"}})
	if got := f.sentToAgents(); len(got) != 1 || len(s.workCards()) != 0 {
		t.Fatalf("sent %v, cards %+v", got, s.workCards())
	}
}

// A repeated callback while the answer is still being sent (a redelivered webhook, a second tap, phone and watch
// together) is answered OK and the first instruction reaches the agent once, not twice; a different answer racing it
// is ignored.
func TestWorkCardAnswerDeliveredOnce(t *testing.T) {
	s, f := workService(t)
	c := stopped("s1", "A 还是 B？")
	f.setSessions("box", c)
	card := seedWorkCard(t, s, c, "选哪个", []proto.Question{{Question: "A 还是 B？", Options: []proto.QuestionOption{{Label: "A"}, {Label: "B"}}}})

	inside := make(chan struct{})
	release := make(chan struct{})
	defer func() { // let the in-flight goroutine return when the test ends early
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	f.onSend = func(f *fakeHub, _ map[string]any) {
		close(inside)
		<-release
	}
	rawA, _ := json.Marshal(proto.Resolution{Answers: map[string]string{"A 还是 B？": "A"}})
	rawB, _ := json.Marshal(proto.Resolution{Answers: map[string]string{"A 还是 B？": "B"}})
	var firstErr error
	done := make(chan struct{})
	go func() {
		_, firstErr = s.Action(context.Background(), Action{Op: "answer", InteractionID: card, Answer: rawA})
		close(done)
	}()
	<-inside
	// The same callback again (with a different answer) while the first send is in flight. Without the claim it
	// queues on the fake's lock and sends a second instruction once the first returns.
	type actionOut struct {
		r   ActionResult
		err error
	}
	again := make(chan actionOut, 1)
	go func() {
		r, err := s.Action(context.Background(), Action{Op: "answer", InteractionID: card, Answer: rawB})
		again <- actionOut{r, err}
	}()
	select {
	case a := <-again:
		if a.err != nil || !a.r.OK {
			t.Fatalf("the repeated callback: %+v %v", a.r, a.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the repeated callback blocked behind the first send instead of being answered at once")
	}
	close(release)
	<-done
	if firstErr != nil {
		t.Fatal(firstErr)
	}
	if got := f.sentToAgents(); len(got) != 1 || !strings.Contains(got[0], "A 还是 B？ → A") || strings.Contains(got[0], "→ B") {
		t.Fatalf("sent %v", got)
	}
	s.work.mu.Lock()
	left := s.work.answering[card]
	s.work.mu.Unlock()
	if left {
		t.Fatal("the answering mark was left")
	}
	// A repeat after the delivery finished is gone, as before.
	if _, err := s.Action(context.Background(), Action{Op: "answer", InteractionID: card, Answer: rawA}); err == nil {
		t.Fatal("a later repeat was accepted")
	} else if re := (*rpc.Error)(nil); !errors.As(err, &re) || re.Code != CodeGone {
		t.Fatalf("a later repeat: %v", err)
	}
}

// While an answer is being sent, a tick can find the card "not out" and put it back under the same id: once the
// delivery finished, the turn's work no longer names the card, so the resurrected card must go too. Otherwise a later
// tap on it finds and sends the same instruction again.
func TestDeliveredCardResurrectedByTickGoesAfterSend(t *testing.T) {
	s, f := workService(t)
	c := stopped("s1", "A 还是 B？")
	f.setSessions("box", c)
	card := seedWorkCard(t, s, c, "选哪个", []proto.Question{{Question: "A 还是 B？", Options: []proto.QuestionOption{{Label: "A"}, {Label: "B"}}}})
	v := s.newWorkView(context.Background()) // the session view from before the send blocks it
	v.machines()                             // read the device and session before the fake's lock is held by the send
	v.sessions("box")

	inside := make(chan struct{})
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	f.onSend = func(f *fakeHub, _ map[string]any) {
		close(inside)
		<-release
	}
	raw, _ := json.Marshal(proto.Resolution{Answers: map[string]string{"A 还是 B？": "A"}})
	finished := make(chan struct{})
	go func() {
		_, _ = s.Action(context.Background(), Action{Op: "answer", InteractionID: card, Answer: raw})
		close(finished)
	}()
	<-inside
	// A tick while the send is in flight (the delay keeps its snapshot publish off the fake's held lock).
	workPublishDelay = time.Hour
	s.cardTick(context.Background(), v, [2]string{"box", "s1"}, turnEnd.Add(time.Minute))
	workPublishDelay = 0
	if cards := s.workCards(); len(cards) != 1 || cards[0].ID != card {
		t.Fatalf("the tick did not put the card back: %+v", cards)
	}
	close(release)
	<-finished
	if cards := s.workCards(); len(cards) != 0 {
		t.Fatalf("the resurrected card stayed after the delivery: %+v", cards)
	}
	if _, err := s.Action(context.Background(), Action{Op: "answer", InteractionID: card, Answer: raw}); err == nil {
		t.Fatal("the resurrected card could still be answered")
	} else if re := (*rpc.Error)(nil); !errors.As(err, &re) || re.Code != CodeGone {
		t.Fatalf("the resurrected card: %v", err)
	}
	if got := f.sentToAgents(); len(got) != 1 {
		t.Fatalf("sent %v", got)
	}
}

// Each wake looks at its session right before it is sent, not at what the pass read: the user went on with the
// second while the first was being sent.
func TestWakeLooksRightBefore(t *testing.T) {
	s, f := workService(t)
	c1, c2 := stopped("s1", "Waiting for CI."), stopped("s2", "Waiting for CI.")
	f.setSessions("box", c1, c2)
	seedWorkWake(t, s, c1, "Waiting for CI", "CI completes", "Run tests", 2*time.Minute)
	seedWorkWake(t, s, c2, "Waiting for CI", "CI completes", "Run tests", 2*time.Minute)
	f.onSend = func(f *fakeHub, p map[string]any) {
		for i := range f.sessions["box"] {
			f.sessions["box"][i].Status = proto.StatusWorking // the user typed into the other one meanwhile
		}
	}
	s.workTick(context.Background(), time.Now().Add(6*time.Minute))
	if got := f.sentToAgents(); len(got) != 1 {
		t.Fatalf("sent %v", got)
	}
}
