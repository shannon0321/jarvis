package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// assistantViewAs is GET /api/v1/assistant's answer to a caller of role ("" a test's own, a full device).
func assistantViewAs(t *testing.T, s *Service, role string) map[string]any {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/api/v1/assistant", nil)
	if role != "" {
		r.Header.Set(RoleHeader, role)
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); w.Code != http.StatusOK || err != nil {
		t.Fatalf("view as %q: %d %s %v", role, w.Code, w.Body, err)
	}
	return out
}

func setAssistantName(f *fakeHub, name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hello.AssistantName = name
}

func TestTheViewSaysTheOwnerAndTheAssistantsName(t *testing.T) {
	f := newFakeHub().withMachine()
	f.hello.Owner, f.hello.AssistantName = "Alice", "Friday"
	s := newTestService(t, f)

	full := assistantViewAs(t, s, "")
	owner, _ := full["owner"].(map[string]any)
	if owner["name"] != "Alice" || owner["team"] != "" || owner["chosen"] != false || owner["hue"] == "" || full["assistant_name"] != "Friday" {
		t.Fatalf("view: owner %v, assistant_name %v", owner, full["assistant_name"])
	}
	// An extension is not told who the owner is; the voice reads the assistant's name.
	extension := assistantViewAs(t, s, roleExtension)
	if _, told := extension["owner"]; told || extension["assistant_name"] != "Friday" {
		t.Fatalf("an extension's view: owner %v, assistant_name %v", extension["owner"], extension["assistant_name"])
	}
	setAssistantName(f, "")
	if got, said := assistantViewAs(t, s, "")["assistant_name"]; said {
		t.Fatalf("an unnamed assistant: assistant_name %v", got)
	}
}

// Whatever read manager.json's owner name reads the name in effect, and the standing rules say the assistant's name.
func TestTheNameInEffectReachesEveryReader(t *testing.T) {
	f := newFakeHub().withMachine()
	f.hello.Owner, f.hello.AssistantName = "Alice", "Friday"
	s := newTestService(t, f)
	ctx := t.Context()
	if w := request(s, http.MethodPut, "/api/v1/assistant/owner", `{"name":"Bob"}`); w.Code != http.StatusOK {
		t.Fatalf("save: %d %s", w.Code, w.Body)
	}
	f.mu.Lock()
	told := slices.Contains(f.events, "assistant_owner")
	f.mu.Unlock()
	if !told || len(s.rulesDue) != 1 {
		t.Fatalf("the apps told: %v; the standing rules due: %d", told, len(s.rulesDue))
	}
	if _, err := s.guestPrepare(ctx, "server"); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	guest, _ := f.guestPrepared[0]["rules_md"].(string)
	f.mu.Unlock()
	standing := prompts.RenderAssistantRules(s.assistantPrompt(ctx, "server", false, s.settings(ctx)))
	space := s.spaceRules(ctx, "server", trackEntry{Slug: testSpaceRow.Slug, Title: testSpaceRow.Title})
	for reader, got := range map[string]string{
		"standing rules": standing,
		"space rules":    space,
		"guest rules":    guest,
		"the Inbox":      inboxTodos{s}.Owner(ctx),
		"the channels":   channelDomainHost{s}.MessageProfile(ctx).Owner,
	} {
		if !strings.Contains(got, "Bob") || strings.Contains(got, "Alice") {
			t.Errorf("%s: %q", reader, clip(got, 200))
		}
	}
	for reader, c := range map[string]struct{ got, want string }{
		"standing rules": {standing, "You are Friday, Bob's assistant. Work in"},
		"space rules":    {space, "You are Friday, Bob's assistant in the Persona"},
	} {
		if !strings.Contains(c.got, c.want) {
			t.Errorf("%s lacks %q", reader, c.want)
		}
	}
	// With no name of its own the assistant reads as before.
	setAssistantName(f, "")
	if got := prompts.RenderAssistantRules(s.assistantPrompt(ctx, "server", false, s.settings(ctx))); !strings.Contains(got, "You are Bob's Persona assistant. Work in") {
		t.Errorf("an unnamed assistant's rules: %q", clip(got, 200))
	}
}

func TestTheOwnerCanJustSayWhatToCallThem(t *testing.T) {
	_, s, _ := mainRecoveryService(t)
	call := func(args string) (string, bool) { return mainSettingsCall(t, s, args) }
	if out, failed := call(`{"action":"get","key":"assistant.owner_name"}`); failed || out != "(none)" {
		t.Fatalf("get before: %q %v", out, failed)
	}
	out, failed := call(`{"action":"set","key":"assistant.owner_name","value":"  Alice "}`)
	if failed || !strings.Contains(out, "assistant.owner_name is now Alice.") {
		t.Fatalf("set: %q %v", out, failed)
	}
	if o, err := s.owner.Now(t.Context()); err != nil || o.Name != "Alice" || !o.Chosen {
		t.Fatalf("saved: %+v %v", o, err)
	}
	if out, _ := call(`{"action":"get","key":"assistant.owner_name"}`); out != "Alice" {
		t.Fatalf("get: %q", out)
	}
	for _, value := range []string{`"Persona"`, `"a\u202eb"`, `""`, `5`} {
		if out, failed := call(`{"action":"set","key":"assistant.owner_name","value":` + value + `}`); !failed {
			t.Errorf("%s was taken: %q", value, out)
		}
	}
	if o, _ := s.owner.Now(t.Context()); o.Name != "Alice" {
		t.Fatalf("a refused name moved it: %+v", o)
	}
}

// preparingHub is a fake hub that says when it was asked to write the standing rules.
type preparingHub struct {
	*fakeHub
	asked chan string
}

func (h preparingHub) DeviceCall(ctx context.Context, p DeviceCall) (json.RawMessage, error) {
	out, err := h.fakeHub.DeviceCall(ctx, p)
	if p.Method == DeviceAssistantPrepare {
		h.fakeHub.mu.Lock()
		rules, _ := h.fakeHub.prepared[len(h.fakeHub.prepared)-1]["rules_md"].(string)
		h.fakeHub.mu.Unlock()
		h.asked <- rules
	}
	return out, err
}

// A rename arrives in the hub's hello, and the standing rules are written then, not at the next tick.
func TestARenameWritesTheStandingRulesAtOnce(t *testing.T) {
	f := spaceHub()
	f.devices[0].Online = true
	hub := preparingHub{f, make(chan string, 4)}
	store := &memStore{}
	s := withSettings(t, f, New(Options{Hub: hub, Store: func() Store { return store }, Logf: testLogf(t)}))
	setSettings(t, s, func(v *Settings) { v.MachineID = "server" })
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); s.instructionsLoop(ctx) }()
	defer func() { stop(); <-done }()
	written := func() string {
		t.Helper()
		select {
		case rules := <-hub.asked:
			return rules
		case <-time.After(10 * time.Second):
			t.Fatal("the standing rules were not written")
			return ""
		}
	}
	if rules := written(); !strings.Contains(rules, "Persona assistant.") {
		t.Fatalf("at the start: %q", clip(rules, 200))
	}
	bus := &BusHub{svc: s, helloed: make(chan struct{})}
	renamed := func(name string) {
		t.Helper()
		setAssistantName(f, name)
		raw, _ := json.Marshal(Hello{AssistantName: name, Assistant: assistantwire.Placement{MachineID: "server"}})
		if err := bus.event(ctx, busEvent{name: assistantwire.EventUpdated, params: raw}); err != nil {
			t.Fatal(err)
		}
	}
	renamed("Kira")
	if rules := written(); !strings.Contains(rules, "You are Kira, the user's assistant.") {
		t.Fatalf("after the rename: %q", clip(rules, 200))
	}
	// The same name again asks for nothing.
	renamed("Kira")
	if len(s.rulesDue) != 0 {
		t.Fatal("asked again for no change")
	}
}
