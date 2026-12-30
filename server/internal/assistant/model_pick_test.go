package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestCarriedMainStartIgnoresUnnamedServiceTier(t *testing.T) {
	ctx := context.Background()
	s, f := pickFixture(t)
	if r := putPick(t, s, "main", `{"launcher":"cx","model":"gpt-5","effort":"low"}`); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	if _, err := s.clearMain(ctx, ""); err != nil {
		t.Fatal(err)
	}
	code, _ := startConv(t, s, `{"prompt":"hi","main":true,"service_tier":"priority"}`)
	p := f.lastSend(t)
	// The tier belonged to a setup the client did not name. The carried pick still runs, but never inherits that tier.
	if code != 200 || p["launcher"] != "cx" || p["model"] != "gpt-5" || p["effort"] != "low" || p["service_tier"] != nil {
		t.Fatalf("under-specified Fast reached the carried pick: %d %v", code, p)
	}
}

func TestBusHelloNamesAssistantStartServiceTier(t *testing.T) {
	b := NewBusHub(BusOptions{Hub: "http://[fd00::20]:18660", Token: "t"})
	p, _ := b.client.HelloParams().(map[string]any)
	caps, _ := p["capabilities"].([]string)
	if !slices.Contains(caps, assistantwire.CapabilityAssistantStartServiceTier) {
		t.Fatalf("manager does not advertise first-message Fast: %v", caps)
	}
}

// pickFixture is mainChatFixture with the main conversation "main" and a side conversation "side" (on cx) on "server",
// Model configuration › Main chat on gw, and two more providers: "far", kept off every computer, and "own", which
// skips computers with their own Claude Code sign-in (as "server" has).
func pickFixture(t *testing.T) (*Service, *fakeHub) {
	t.Helper()
	s, f := mainChatFixture(t)
	putLaunchers(t, s,
		storedLauncher{ManagedLauncher: proto.ManagedLauncher{Name: "gw", BaseURL: "https://gw.example", Model: "m1"}},
		storedLauncher{ManagedLauncher: proto.ManagedLauncher{Name: "codex-gw", Agent: "codex", BaseURL: "https://gw.example/v1", Model: "gpt"}},
		storedLauncher{ManagedLauncher: proto.ManagedLauncher{Name: "far", BaseURL: "https://far.example", Model: "m2"}, Share: shareNone},
		storedLauncher{ManagedLauncher: proto.ManagedLauncher{Name: "own", BaseURL: "https://own.example", Model: "m3", OwnService: proto.OwnServiceSkip}})
	f.ownServices = map[string]proto.OwnServiceState{"server/claude": {Agent: "claude", Known: true, Own: true}}
	setModel(t, s, "assistant", ModelBinding{Provider: "launcher.gw"})
	setSettings(t, s, func(v *Settings) { v.Main = "main" })
	f.setSessions("server", proto.Session{SessionID: "main", Assistant: true, Launcher: "gw"},
		proto.Session{SessionID: "side", Assistant: true, Launcher: "cx", Model: "gpt-5"},
		proto.Session{SessionID: "agent", Launcher: "claude"})
	return s, f
}

// appRequest is an app's request as the hub relays it (http.request), in lang.
func appRequest(t *testing.T, s *Service, method, path, body, lang string) *httptest.ResponseRecorder {
	t.Helper()
	path, query, _ := strings.Cut(path, "?")
	res, err := serveHTTP(context.Background(), s, assistantwire.HTTPRequest{Method: method, Path: path, Query: query, Body: []byte(body),
		Header: map[string][]string{"Accept-Language": {lang}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	w.Code = res.Status
	w.Body.Write(res.Body)
	return w
}

// putPick is an app's PUT …/model in English.
func putPick(t *testing.T, s *Service, sid, body string) *httptest.ResponseRecorder {
	t.Helper()
	return appRequest(t, s, "PUT", "/api/v1/assistant/conversations/"+sid+"/model", body, "en")
}

// errorBody is an error answer's code and words.
func errorBody(t *testing.T, r *httptest.ResponseRecorder) (code, msg string) {
	t.Helper()
	var b struct {
		Code  string `json:"code"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &b); err != nil {
		t.Fatalf("%d %s: %v", r.Code, r.Body.String(), err)
	}
	return b.Code, b.Error
}

func send(t *testing.T, s *Service, sid string, params map[string]any) (map[string]any, error) {
	t.Helper()
	params["text"] = "hi"
	return s.SendParams(context.Background(), SendParams{MachineID: "server", SessionID: sid, Lang: "en", Params: params})
}

// A pick is kept with the conversation: the route answers it, the snapshot carries it to every device as model_pick,
// and DELETE goes back to following the default (twice is no error).
func TestModelPickIsKeptAndCleared(t *testing.T) {
	s, f := pickFixture(t)
	r := putPick(t, s, "main", `{"launcher":" cx ","model":"gpt-5","effort":"high"}`)
	if r.Code != 200 {
		t.Fatalf("PUT: %d %s", r.Code, r.Body.String())
	}
	var out struct {
		OK        bool             `json:"ok"`
		ModelPick *proto.ModelPick `json:"model_pick"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &out); err != nil || !out.OK || out.ModelPick == nil ||
		*out.ModelPick != (proto.ModelPick{Launcher: "cx", Model: "gpt-5", Effort: "high"}) {
		t.Fatalf("PUT answer: %s %v", r.Body.String(), err)
	}
	view := func() *proto.ModelPick {
		for _, v := range f.lastSnapshot().Sessions {
			if v.SessionID == "main" {
				return v.ModelPick
			}
		}
		return nil
	}
	if p := view(); p == nil || p.Launcher != "cx" || p.Model != "gpt-5" || p.Effort != "high" || f.lastSnapshot().Partial {
		t.Fatalf("snapshot: %+v", p)
	}
	if raw, _ := json.Marshal(proto.Session{SessionID: "main", ModelPick: view()}); !strings.Contains(string(raw), `"model_pick":{"launcher":"cx","model":"gpt-5","effort":"high"}`) {
		t.Fatalf("conversation JSON: %s", raw)
	}
	// The book is in the store: a restarted manager has it.
	again := newServiceOn(t, f, s.store())
	if p, ok := again.modelPickOf(context.Background(), "server", "main"); !ok || p.Launcher != "cx" {
		t.Fatalf("after a restart: %+v %v", p, ok)
	}
	for range 2 {
		if r := request(s, "DELETE", "/api/v1/assistant/conversations/main/model", ""); r.Code != 200 {
			t.Fatalf("DELETE: %d %s", r.Code, r.Body.String())
		}
	}
	if p := view(); p != nil {
		t.Fatalf("still picked: %+v", p)
	}
	// Any assistant conversation keeps its own pick (#9248), side by side with the main one's; an Agent's PUT is refused.
	if r := putPick(t, s, "side", `{"launcher":"claude","model":"opus"}`); r.Code != 200 {
		t.Fatalf("side pick: %d %s", r.Code, r.Body.String())
	}
	if picks, _ := s.modelPicksSet(); len(picks) != 1 || picks["side"].Model != "opus" {
		t.Fatalf("the side pick: %v", picks)
	}
	if r := putPick(t, s, "agent", `{"launcher":"claude"}`); r.Code != 400 {
		t.Fatalf("an Agent's pick: %d %s", r.Code, r.Body.String())
	}
}

// A message that picks nothing runs on the main conversation's pick; one that picks a launcher or a model (an older
// app) runs on that; an effort sent with the message wins over the pick's. Another assistant conversation runs on its
// own pick the same way (#9248), and on what it started with until it has one.
func TestSendRunsOnThePick(t *testing.T) {
	s, _ := pickFixture(t)
	if r := putPick(t, s, "main", `{"launcher":"cx","model":"gpt-5","effort":"high"}`); r.Code != 200 {
		t.Fatalf("PUT main: %d %s", r.Code, r.Body.String())
	}
	p, err := send(t, s, "main", map[string]any{})
	if err != nil || p["launcher"] != "cx" || p["model"] != "gpt-5" || p["effort"] != "high" || p["model_fingerprint"] == nil {
		t.Fatalf("main on its pick: %v %v", p, err)
	}
	if p, err := send(t, s, "side", map[string]any{}); err != nil || p["launcher"] != "cx" {
		t.Fatalf("side runs on what it started with until it picks: %v %v", p, err)
	}
	if r := putPick(t, s, "side", `{"launcher":"claude","model":"opus"}`); r.Code != 200 {
		t.Fatalf("PUT side: %d %s", r.Code, r.Body.String())
	}
	if p, err := send(t, s, "side", map[string]any{}); err != nil || p["launcher"] != "claude" || p["model"] != "opus" {
		t.Fatalf("side on its own pick: %v %v", p, err)
	}
	if p, err := send(t, s, "main", map[string]any{"effort": "low"}); err != nil || p["launcher"] != "cx" || p["effort"] != "low" {
		t.Fatalf("the message's effort: %v %v", p, err)
	}
	if p, err := send(t, s, "main", map[string]any{"launcher": "claude"}); err != nil || p["launcher"] != "claude" || p["model"] != nil {
		t.Fatalf("a message's own launcher: %v %v", p, err)
	}
	if p, err := send(t, s, "main", map[string]any{"model": "sonnet"}); err != nil || p["launcher"] != "gw" || p["model"] != "sonnet" {
		t.Fatalf("a message's own model (the default launcher, as before): %v %v", p, err)
	}
	if r := request(s, "DELETE", "/api/v1/assistant/conversations/main/model", ""); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	if p, err := send(t, s, "main", map[string]any{}); err != nil || p["launcher"] != "gw" || p["model"] != nil {
		t.Fatalf("back on the default: %v %v", p, err)
	}
}

func TestMainChatSwitchesFoldedAgyModelsWithinTheSameSession(t *testing.T) {
	s, f := pickFixture(t)
	setModel(t, s, purposeMain, ModelBinding{Provider: "launcher.agy-rt", Model: "gemini-4-carbon-high", Effort: "high"})
	f.setSessions("server", proto.Session{SessionID: "main", Assistant: true, Launcher: "agy-rt",
		Agent: "agy", Model: "gemini-4-carbon-high", SourceKind: proto.SourceRuntime, SourceInstanceID: "agy"})
	models := modelcatalog.Project("agy-rt", proto.LauncherModels{Agent: "agy", Models: []proto.AgentModel{
		{ID: "gemini-4-carbon-high", Name: "Gemini 4 Carbon"},
		{ID: "gemini-4-neon-high", Name: "Gemini 4 Neon", Default: true},
		{ID: "gemini-4-neon-xhigh", Name: "Gemini 4 Neon"},
	}})
	f.answerNode(assistantwire.DeviceLaunchersModels, func(string, json.RawMessage) (any, error) { return models, nil })
	for _, tc := range []struct{ family, effort string }{{"gemini-4-neon", "xhigh"}, {"gemini-4-carbon", "high"}} {
		body, _ := json.Marshal(proto.ModelPick{Launcher: "agy-rt", Model: tc.family, Effort: tc.effort})
		if r := putPick(t, s, "main", string(body)); r.Code != http.StatusOK {
			t.Fatalf("pick %s: %d %s", tc.family, r.Code, r.Body.String())
		}
		p, err := send(t, s, "main", map[string]any{"session_id": "main"})
		if err != nil {
			t.Fatalf("send %s: %v", tc.family, err)
		}
		if p["session_id"] != "main" || p["launcher"] != "agy-rt" || p["model"] != tc.family+"-"+tc.effort || p["effort"] != "" {
			t.Fatalf("same-session send for %s: %v", tc.family, p)
		}
	}
	r := putPick(t, s, "main", `{"launcher":"agy-rt","model":"gemini-4-carbon","effort":"xhigh"}`)
	if code, _ := errorBody(t, r); r.Code != http.StatusConflict || code != assistantwire.CodeLauncherModelUnavailable ||
		!strings.Contains(r.Body.String(), `"delivered":"none"`) {
		t.Fatalf("unavailable variant: %d %s", r.Code, r.Body.String())
	}
}

// The route refuses what could never run: a launcher out of the computer's device scope or missing there (with the
// codes the apps act on), one that can't run the assistant, a model that is no id or a launcher that takes none, an
// effort no agent knows, a read-only device. A conversation that is no assistant conversation — an Agent, an unknown
// id — gets the not-an-assistant-conversation refusal before any launcher check; an unknown machine still 404s first.
func TestModelPickRefusals(t *testing.T) {
	s, f := pickFixture(t)
	f.modelsLocked = map[string]string{"cx": "it passes --model itself"}
	f.answerNode(assistantwire.DeviceLaunchersModels, func(_ string, params json.RawMessage) (any, error) {
		var p struct {
			Name string `json:"name"`
		}
		_ = json.Unmarshal(params, &p)
		res := proto.LauncherModels{Agent: launcherAgent(p.Name), Models: []proto.AgentModel{}, Locked: f.modelsLocked[p.Name]}
		if p.Name == "agy-rt" {
			res.Agent = "agy" // an agent the node starts with no model
		}
		return res, nil
	})
	notAssistant := "Only an assistant conversation"
	for _, c := range []struct {
		name, sid, body string
		status          int
		code, words     string
	}{
		{"out of scope", "main", `{"launcher":"far"}`, 409, proto.CodeLauncherOutOfScope, "far stays with the hub"},
		{"own sign-in", "main", `{"launcher":"own"}`, 409, proto.CodeLauncherOwnService, "own"},
		{"missing", "main", `{"launcher":"gone"}`, 409, proto.CodeLauncherMissing, "“gone”"},
		{"can't run the assistant", "main", `{"launcher":"cc-relay"}`, 400, "", "can’t run assistant chats"},
		{"no launcher", "main", `{"model":"opus"}`, 400, "", "Choose a model provider"},
		{"no model id", "main", `{"launcher":"claude","model":"-rf"}`, 400, "", "-rf"},
		{"locked", "main", `{"launcher":"cx","model":"gpt-5"}`, 400, "", "sets its own model"},
		{"takes no model", "main", `{"launcher":"agy-rt","model":"m"}`, 400, "", "doesn’t take a model choice"},
		{"effort", "main", `{"launcher":"claude","effort":"turbo"}`, 400, "", "turbo"},
		{"an Agent conversation", "agent", `{"launcher":"claude"}`, 400, "", notAssistant},
		{"an unknown conversation", "nope", `{"launcher":"claude"}`, 400, "", notAssistant},
		{"unknown machine", "side", `{"launcher":"claude","machine_id":"elsewhere"}`, 404, "", "unknown machine"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := putPick(t, s, c.sid, c.body)
			code, words := errorBody(t, r)
			if r.Code != c.status || c.code != "" && code != c.code || !strings.Contains(words, c.words) {
				t.Fatalf("%d %s", r.Code, r.Body.String())
			}
		})
	}
	if _, ok := s.modelPicksSet(); !ok {
		t.Fatal("book unreadable")
	}
	if picks, _ := s.modelPicksSet(); len(picks) != 0 {
		t.Fatalf("a refused pick was kept: %v", picks)
	}
	// Without the launcher list nothing is refused on a guess, and a typed model the list lacks is kept (#1644).
	f.modelsLocked = nil
	if r := putPick(t, s, "main", `{"launcher":"cx","model":"vendor/typed-1"}`); r.Code != 200 {
		t.Fatalf("typed model: %d %s", r.Code, r.Body.String())
	}

	// A guest conversation is an assistant conversation like the others, and being a guest changes nothing.
	if err := s.putSetting(context.Background(), guestsKey, map[string]*guestConv{"side": {MachineID: "server", Tools: []string{"x"}, At: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	s.guests = guestBook{}
	if r := putPick(t, s, "side", `{"launcher":"claude"}`); r.Code != 200 {
		t.Fatalf("guest: %d %s", r.Code, r.Body.String())
	}
	if picks, _ := s.modelPicksSet(); len(picks) != 2 { // the typed-model pick on "main" above and the guest's
		t.Fatalf("picks: %v", picks)
	}

	for _, method := range []string{"PUT", "DELETE"} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, "/api/v1/assistant/conversations/main/model", strings.NewReader(`{"launcher":"claude"}`))
		req.Header.Set(RoleHeader, "read")
		s.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("read-only %s: %d %s", method, w.Code, w.Body.String())
		}
	}
}

// A pick that can't run any more refuses the message with why (the codes the hub words and the apps act on) and is
// never swapped for another launcher; the default's own fallback stays as it was.
func TestSendRefusesAPickThatCantRun(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		launcher, code, words string
	}{
		{"far", proto.CodeLauncherOutOfScope, "far stays with the hub"},
		{"own", proto.CodeLauncherOwnService, "own"},
		{"gone", proto.CodeLauncherMissing, "gone"},
		{"cc-relay", CodeBadRequest, "can’t run assistant chats, so this message wasn’t sent"},
	} {
		t.Run(c.launcher, func(t *testing.T) {
			s, f := pickFixture(t)
			// Picked while it could run: kept as it was.
			if err := s.setModelPick(ctx, "main", &modelPick{MachineID: "server", Launcher: c.launcher, Model: "m", At: time.Now()}); err != nil {
				t.Fatal(err)
			}
			p, err := send(t, s, "main", map[string]any{})
			var re *rpc.Error
			if !errors.As(err, &re) || re.Code != c.code || !strings.Contains(re.Message+string(re.Data), c.words) {
				t.Fatalf("sent anyway or the wrong refusal: %v %v", p, err)
			}
			if len(f.sends) != 0 {
				t.Fatalf("reached the node: %v", f.sends)
			}
			if _, ok := s.modelPickOf(ctx, "server", "main"); !ok {
				t.Fatal("the refused pick was dropped")
			}
		})
	}
	// The default's launcher that can't run it still gives way to one that can (finishMainChatModel), as before.
	s, _ := pickFixture(t)
	setModel(t, s, "assistant", ModelBinding{Provider: "launcher.cx"})
	if p, err := send(t, s, "main", map[string]any{}); err != nil || p["launcher"] == "codex-gw" || p["launcher"] == nil {
		t.Fatalf("default fallback: %v %v", p, err)
	}
}

// A pick kept for another computer is never applied: the conversation runs on what it started with.
func TestModelPickIsTheConversationsMachines(t *testing.T) {
	s, _ := pickFixture(t)
	if err := s.setModelPick(context.Background(), "side", &modelPick{MachineID: "other", Launcher: "claude", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if p, err := send(t, s, "side", map[string]any{}); err != nil || p["launcher"] != "cx" {
		t.Fatalf("a stored side pick was applied: %v %v", p, err)
	}
}

// The main chat's picker says what it can't run here and why; hidden launchers stay out, and so does what runs.
func TestMainChatPickerListsWhatItCantRun(t *testing.T) {
	s, _ := pickFixture(t)
	stored := s.storedLaunchers(context.Background())
	putLaunchers(t, s, append(stored,
		storedLauncher{ManagedLauncher: proto.ManagedLauncher{Name: "resp", Kind: "api", API: "responses", BaseURL: "https://r.example", Model: "x"}, DisplayName: "Resp API"},
		storedLauncher{ManagedLauncher: proto.ManagedLauncher{Name: "chat", Kind: "api", API: "chat", BaseURL: "https://c.example", Model: "x"}},
		storedLauncher{ManagedLauncher: proto.ManagedLauncher{Name: "msgs", Kind: "api", API: "messages", BaseURL: "https://m.example", Model: "x"}},
		storedLauncher{ManagedLauncher: proto.ManagedLauncher{Name: "far-resp", Kind: "api", API: "responses", BaseURL: "https://f.example", Model: "x"}, Share: shareNone})...)
	if err := s.putSetting(context.Background(), launchersHiddenKey, []string{"omp"}); err != nil {
		t.Fatal(err)
	}
	r := appRequest(t, s, "GET", "/api/v1/machines/server/launchers?purpose=assistant", "", "en")
	if r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body.String())
	}
	var out struct {
		Launchers   []proto.Launcher      `json:"launchers"`
		Unavailable []unavailableLauncher `json:"unavailable"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, u := range out.Unavailable {
		got = append(got, u.Name+":"+u.Kind+":"+u.Agent+":"+u.API+":"+u.Code)
		if u.Reason == "" {
			t.Errorf("%s has no reason", u.Name)
		}
	}
	want := []string{
		"cc-relay:launcher:claude::not_main_chat",
		"far:launcher:::launcher_out_of_scope",
		"own:launcher:::launcher_own_service",
		"resp:api::responses:api_protocol",
		"chat:api::chat:api_protocol",
		"far-resp:api::responses:api_protocol",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("unavailable:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, u := range out.Unavailable {
		switch u.Name {
		case "resp":
			if u.DisplayName != "Resp API" || !strings.Contains(u.Reason, "Responses API") {
				t.Errorf("resp: %+v", u)
			}
		case "chat":
			if !strings.Contains(u.Reason, "Chat Completions API") {
				t.Errorf("chat: %+v", u)
			}
		case "far":
			if !strings.Contains(u.Reason, "Settings › Model providers") {
				t.Errorf("far: %+v", u)
			}
		}
	}
	for _, l := range out.Launchers {
		if slices.ContainsFunc(out.Unavailable, func(u unavailableLauncher) bool { return u.Name == l.Name }) {
			t.Errorf("%s is both listed and unavailable", l.Name)
		}
	}
	if !slices.ContainsFunc(out.Launchers, func(l proto.Launcher) bool { return l.Name == "msgs" }) {
		t.Error("a Messages API provider is not listed")
	}
	// In the request's language. New Agent's picker lists only what its own-service rule leaves out here (#8109): the
	// rest are the main chat's reasons, or a scope the user chose.
	if w := appRequest(t, s, "GET", "/api/v1/machines/server/launchers?purpose=assistant", "", "zh-Hans"); !strings.Contains(w.Body.String(), "跑不了助手对话") {
		t.Fatalf("zh-Hans: %s", w.Body.String())
	}
	r = request(s, "GET", "/api/v1/machines/server/launchers?purpose=agent.new", "")
	out.Unavailable = nil
	if err := json.Unmarshal(r.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Unavailable) != 1 || out.Unavailable[0].Name != "own" || out.Unavailable[0].Code != proto.CodeLauncherOwnService {
		t.Fatalf("agent.new: %s", r.Body.String())
	}
}

// With the fleet on, the main conversation's pick reaches the apps (the snapshot names the machine as changed);
// so does another assistant conversation's (#9248), and an Agent's session never gets one.
func TestFleetConversationCarriesItsPick(t *testing.T) {
	ft := newFleetTest(t)
	machine, _ := ft.s.fleetMachine("mac")
	setSettings(t, ft.s, func(v *Settings) { v.Main, v.MainMachineID = "conv", machine.ID })
	conv := proto.Session{SessionID: "conv", Agent: "claude", Cwd: machine.assistantCwd(), Status: proto.StatusIdle}
	agent := proto.Session{SessionID: "agent", Agent: "claude", Cwd: "/home/u/src", PaneID: "p1", Status: proto.StatusIdle}
	ft.d.setSessions("mac", []proto.Session{conv, agent})
	ctx := context.Background()
	for _, id := range []string{"conv", "agent"} {
		if err := ft.s.setModelPick(ctx, id, &modelPick{MachineID: "mac", Launcher: "claude", Model: "opus", At: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	picks := map[string]*proto.ModelPick{}
	for _, sess := range ft.s.decoratedUnarchived("mac") {
		picks[sess.SessionID] = sess.ModelPick
	}
	if p := picks["conv"]; p == nil || p.Launcher != "claude" || p.Model != "opus" {
		t.Fatalf("main conversation: %+v", p)
	}
	if picks["agent"] != nil {
		t.Fatalf("an Agent got a pick: %+v", picks["agent"])
	}
	if err := ft.s.setModelPick(ctx, "conv2", &modelPick{MachineID: "mac", Launcher: "claude", Model: "sonnet", At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	ft.d.setSessions("mac", []proto.Session{conv, agent, {SessionID: "conv2", Agent: "claude", Cwd: machine.assistantCwd(), Status: proto.StatusIdle}})
	for _, sess := range ft.s.decoratedUnarchived("mac") {
		if sess.SessionID == "conv2" && (sess.ModelPick == nil || sess.ModelPick.Model != "sonnet") {
			t.Fatalf("another assistant conversation's pick: %+v", sess.ModelPick)
		}
	}
	old := map[string]SessionView{"conv": {MachineID: "mac", SessionID: "conv"}}
	now := map[string]SessionView{"conv": {MachineID: "mac", SessionID: "conv", ModelPick: &proto.ModelPick{Launcher: "claude"}}}
	if got := changedMachines(old, now); !slices.Equal(got, []string{"mac"}) {
		t.Fatalf("a new pick changes nothing: %v", got)
	}
	if got := changedMachines(now, now); len(got) != 0 {
		t.Fatalf("the same pick changed: %v", got)
	}
}

// The book keeps at most maxModelPicks picks, dropping the oldest.
func TestModelPicksAreBounded(t *testing.T) {
	s, _ := pickFixture(t)
	ctx := context.Background()
	start := time.Now().Add(-time.Hour)
	for i := range maxModelPicks + 2 {
		id := "c" + strconv.Itoa(i)
		if err := s.setModelPick(ctx, id, &modelPick{MachineID: "server", Launcher: "claude", At: start.Add(time.Duration(i) * time.Second)}); err != nil {
			t.Fatal(err)
		}
	}
	picks, _ := s.modelPicksSet()
	if len(picks) != maxModelPicks {
		t.Fatalf("%d picks", len(picks))
	}
	for _, p := range picks {
		if p.At.Before(start.Add(2 * time.Second)) {
			t.Fatalf("an oldest pick stayed: %v", p.At)
		}
	}
}

// A conversation a scheduled task started follows Model configuration › Main chat on every message, also once it is no
// task's current conversation (the apps draw that default for every conversation of origin task, #9248); the same
// conversation keeps running on its own pick once it has one.
func TestTaskStartedConversationFollowsMainChat(t *testing.T) {
	s, f := pickFixture(t)
	ctx := context.Background()
	f.setSessions("server", proto.Session{SessionID: "main", Assistant: true, Launcher: "gw"},
		proto.Session{SessionID: "old-task", Assistant: true, Launcher: "cx", Model: "gpt-5"})
	s.originSet(ctx, "server", "old-task", OriginTask, "task_gone", "")
	if p, err := send(t, s, "old-task", map[string]any{}); err != nil || p["launcher"] != "gw" {
		t.Fatalf("a task's old conversation follows Main chat, not what it ran: %v %v", p, err)
	}
	if r := putPick(t, s, "old-task", `{"launcher":"claude","model":"opus"}`); r.Code != 200 {
		t.Fatalf("PUT: %d %s", r.Code, r.Body.String())
	}
	if p, err := send(t, s, "old-task", map[string]any{}); err != nil || p["launcher"] != "claude" || p["model"] != "opus" {
		t.Fatalf("on its pick: %v %v", p, err)
	}
}

func TestChatModelAdmissionReplay(t *testing.T) {
	const model = "gpt-6.3-astra"
	fixture := func(t *testing.T, binding string) (*Service, *fakeHub) {
		s, f := pickFixture(t)
		f.agentModels = map[string][]proto.AgentModel{"cx": {
			{ID: model, Default: true, ExplicitOnly: true, Efforts: []string{"high", "xhigh"}},
			{ID: "other", Efforts: []string{"low"}},
		}}
		setModel(t, s, "assistant", ModelBinding{Provider: "launcher.agy-rt", Model: "scheduled"})
		setModel(t, s, purposeMain, ModelBinding{Provider: "launcher.cx", Model: binding, Effort: "xhigh"})
		setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.cx", Model: binding, Effort: "high"})
		return s, f
	}
	for _, tc := range []struct{ name, binding, body, want, effort string }{
		{"named main", model, `{"main":true,"prompt":"Inspect."}`, model, "xhigh"},
		{"speed alone", model, `{"main":true,"prompt":"Inspect.","service_tier":"default"}`, model, "xhigh"},
		{"launcher only", model, `{"main":true,"prompt":"Inspect.","launcher":"cx","effort":"high"}`, model, "high"},
		{"named override", model, `{"main":true,"prompt":"Inspect.","launcher":"cx","model":"other","effort":"low"}`, "other", "low"},
		{"active tier", "", `{"main":true,"prompt":"Inspect."}`, model, "xhigh"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, f := fixture(t, tc.binding)
			if tc.binding == "" {
				putTierProfiles(t, s, "economy", map[string]ModelTier{"review": {Launcher: "cx", Model: model, Effort: "high"}}, nil)
			}
			code, sess := startConv(t, s, tc.body)
			if code != http.StatusOK {
				t.Fatalf("first send: %d", code)
			}
			p := f.lastSend(t)
			if p["model"] != tc.want || p["effort"] != tc.effort {
				t.Fatalf("first send: %v", p)
			}
			f.setSessions("server", proto.Session{SessionID: sess.SessionID, Launcher: "cx", Agent: "codex", Assistant: true, Model: tc.want})
			if p, err := send(t, s, sess.SessionID, map[string]any{}); err != nil || p["model"] != tc.want || p["effort"] != tc.effort {
				t.Fatalf("resume: %v %v", p, err)
			}
			if b, err := s.resolveModel(t.Context(), "schedule"); err != nil || b.Provider != "launcher.agy-rt" || b.Model != "scheduled" {
				t.Fatalf("schedule: %+v %v", b, err)
			}
		})
	}
	t.Run("agent", func(t *testing.T) {
		s, _ := fixture(t, model)
		p, err := s.AgentStartParams(t.Context(), AgentStartParams{MachineID: "server", Params: map[string]any{"context_policy": map[string]any{}}})
		if err != nil || p["model"] != model || p["effort"] != "high" {
			t.Fatalf("agent: %v %v", p, err)
		}
		p, err = s.AgentResumeParams(t.Context(), AgentResumeParams{MachineID: "server", SessionID: "external"})
		if err != nil || p["model"] != model || p["effort"] != "high" {
			t.Fatalf("resume: %v %v", p, err)
		}
	})
	t.Run("agent active tier", func(t *testing.T) {
		s, _ := fixture(t, "")
		putTierProfiles(t, s, "economy", map[string]ModelTier{"review": {Launcher: "cx", Model: model, Effort: "xhigh"}}, nil)
		p, err := s.AgentStartParams(t.Context(), AgentStartParams{MachineID: "server"})
		if err != nil || p["model"] != model || p["effort"] != "high" {
			t.Fatalf("agent default: %v %v", p, err)
		}
		p, err = s.AgentResumeParams(t.Context(), AgentResumeParams{MachineID: "server", SessionID: "external"})
		if err != nil || p["model"] != model || p["effort"] != "high" {
			t.Fatalf("resume default: %v %v", p, err)
		}
	})
	t.Run("unqualified default", func(t *testing.T) {
		s, _ := fixture(t, "")
		putTierProfiles(t, s, "economy", map[string]ModelTier{"other": {Launcher: "gw", Model: model}, "empty": {Launcher: "cx"}}, map[string]ModelTier{"review": {Launcher: "cx", Model: model}})
		r := appRequest(t, s, "POST", "/api/v1/assistant/conversations", `{"main":true,"prompt":"Inspect."}`, "en")
		if r.Code != http.StatusBadRequest || !strings.Contains(r.Body.String(), "requires a named model") {
			t.Fatalf("unqualified: %d %s", r.Code, r.Body.String())
		}
	})
}
