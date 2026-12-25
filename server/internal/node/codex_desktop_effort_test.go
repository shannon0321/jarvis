package node

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// withCodexAppModels writes the desktop App's native model metadata.
func withCodexAppModels(t *testing.T, home string, models map[string]codex.ModelEfforts) {
	t.Helper()
	var rows []map[string]any
	for id, model := range models {
		levels := make([]map[string]string, 0, len(model.Levels))
		for _, effort := range model.Levels {
			levels = append(levels, map[string]string{"effort": effort})
		}
		rows = append(rows, map[string]any{"slug": id, "supported_reasoning_levels": levels, "default_reasoning_level": model.Default})
	}
	data, err := json.Marshal(map[string]any{"models": rows})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "models_cache.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// appEffortChat is a chat of a running Codex App (appChat, in no project) whose last turn ran gpt-x at high an hour
// ago, owned by a window of the fake bus; the App's codex lists gpt-x with three levels.
func appEffortChat(t *testing.T) (n *Node, id string, bus *fakeCodexBus, rollout string) {
	return appEffortChatOwned(t, appChat, "")
}

// appEffortChatOwned is appEffortChat with the bus's window owning owned, and later once the App is asked to open it.
func appEffortChatOwned(t *testing.T, owned, later string) (n *Node, id string, bus *fakeCodexBus, rollout string) {
	t.Helper()
	home, bus := startFakeCodexBus(t, owned)
	bus.later = later
	if err := os.WriteFile(filepath.Join(home, ".codex-global-state.json"), []byte(`{"projectless-thread-ids":["`+appChat+`"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	rollout = writeAppRollout(t, home, appChat, cwd, time.Now())
	at := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	cwdJSON, err := json.Marshal(cwd)
	if err != nil {
		t.Fatal(err)
	}
	appendLines(t, rollout,
		`{"timestamp":"`+at+`","type":"turn_context","payload":{"cwd":`+string(cwdJSON)+`,"model":"gpt-x","effort":"high","approval_policy":"never","sandbox_policy":{"type":"danger-full-access"}}}`,
		`{"timestamp":"`+at+`","type":"event_msg","payload":{"type":"task_started"}}`,
		`{"timestamp":"`+at+`","type":"event_msg","payload":{"type":"task_complete"}}`)
	n = remoteTestNode(t)
	n.configureCodex(proto.CodexConfig{Homes: []string{home}})
	id = n.registerCodex(home, appChat, rollout)
	src, _ := n.codexSource(id) // the home as the node spells it
	withCodexAppModels(t, src.home, map[string]codex.ModelEfforts{"gpt-x": {Levels: []string{"low", "high", "ultra"}, Default: "low"}})
	return n, id, bus, rollout
}

func appChatRow(t *testing.T, n *Node) proto.Session {
	t.Helper()
	for _, s := range n.codexSessions(map[string]bool{}) {
		if s.SourceThreadID == appChat {
			return s
		}
	}
	t.Fatal("the App's chat is not listed")
	return proto.Session{}
}

func modesCall(t *testing.T, n *Node, id string, params map[string]any) error {
	t.Helper()
	params["session_id"] = id
	b, _ := json.Marshal(params)
	_, err := n.handle(context.Background(), "session.modes", b)
	return err
}

// A chat of the App offers its model's levels and the effort its last turn ran with; the phone's choice goes to the
// window that owns it for the next turn, as the App's picker does, and shows on the row until a turn starts after it.
func TestCodexAppChatEffortIsSetInTheOwningWindowForItsNextTurn(t *testing.T) {
	n, id, bus, rollout := appEffortChat(t)
	s := appChatRow(t, n)
	// As a thread on an app-server: efforts, and no modes capability (the apps would offer the permission mode too).
	if !slices.Equal(s.Efforts, []string{"low", "high", "ultra"}) || s.Effort != "high" || !s.Capabilities.Send || s.Capabilities.Modes != nil {
		t.Fatalf("row: efforts %v, effort %q, send %v, modes %v", s.Efforts, s.Effort, s.Capabilities.Send, s.Capabilities.Modes)
	}
	if err := modesCall(t, n, id, map[string]any{"effort": "ultra"}); err != nil {
		t.Fatal(err)
	}
	select {
	case p := <-bus.settings:
		want := `{"conversationId":"` + appChat + `","threadSettings":{"effort":"ultra"}}`
		if b, _ := json.Marshal(p); string(b) != want { // no activeTurnId: the next turn, not the running one
			t.Fatalf("update = %s, want %s", b, want)
		}
	default:
		t.Fatal("no update reached the owning window")
	}
	if s := appChatRow(t, n); s.Effort != "ultra" {
		t.Fatalf("after the change the row shows %q", s.Effort)
	}
	// A turn after it records what it ran with: that tells from then on (here the App's picker was changed since).
	at := time.Now().Add(time.Second).UTC().Format(time.RFC3339Nano)
	appendLines(t, rollout, `{"timestamp":"`+at+`","type":"turn_context","payload":{"model":"gpt-x","effort":"low"}}`)
	n.mu.Lock()
	clear(n.metas) // read again now, not after metaMinInterval
	n.mu.Unlock()
	if s := appChatRow(t, n); s.Effort != "low" {
		t.Fatalf("after a later turn the row shows %q, want the turn's", s.Effort)
	}
}

// A change the App does not confirm is not shown as made: refused by the window, not applied, read back otherwise,
// or for a level the model does not take (nothing sent).
func TestCodexAppChatEffortNotConfirmedIsNotShown(t *testing.T) {
	for _, c := range []struct {
		name   string
		set    func(b *fakeCodexBus)
		effort string
		code   string // a refusal's code; "" an error
		sent   bool
	}{
		{"refused", func(b *fakeCodexBus) { b.refuse = "thread-stream-owner-unavailable" }, "ultra", "codex_refused", true},
		{"not applied", func(b *fakeCodexBus) { b.notApplied = true }, "ultra", "codex_refused", true},
		{"read back unchanged", func(b *fakeCodexBus) { b.unchanged = true }, "ultra", "", true},
		{"a level the model lacks", func(*fakeCodexBus) {}, "max", "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			n, id, bus, _ := appEffortChat(t)
			bus.mu.Lock()
			c.set(bus)
			bus.mu.Unlock()
			err := modesCall(t, n, id, map[string]any{"effort": c.effort})
			if err == nil {
				t.Fatal("taken")
			}
			if c.code != "" {
				if code, _ := refusalOf(t, err); code != c.code {
					t.Fatalf("refusal %s (%v), want %s", code, err, c.code)
				}
			}
			select {
			case p := <-bus.settings:
				if !c.sent {
					t.Fatalf("sent %v", p)
				}
			default:
				if c.sent {
					t.Fatal("nothing reached the window")
				}
			}
			if s := appChatRow(t, n); s.Effort != "high" {
				t.Fatalf("the row shows %q, want the last turn's", s.Effort)
			}
		})
	}
}

// Model and effort change in the owning window (preserving provider-prefixed slugs and reconciling incompatible
// efforts), while permission modes and invalid model IDs are refused without reaching the App.
func TestCodexAppChatSwitchesModelAndEffort(t *testing.T) {
	n, id, bus, rollout := appEffortChat(t)
	src, _ := n.codexSource(id)
	withCodexAppModels(t, src.home, map[string]codex.ModelEfforts{
		"gpt-x":          {Levels: []string{"low", "high", "ultra"}, Default: "low"},
		"acme/gpt-5-pro": {Levels: []string{"low", "medium"}, Default: "medium"},
		"beta/gpt-5-pro": {Levels: []string{"low", "high", "xhigh"}, Default: "high"},
	})
	if s := appChatRow(t, n); s.Capabilities.Model == nil || !*s.Capabilities.Model {
		t.Fatalf("row should advertise model capability: %+v", s.Capabilities)
	}
	for _, p := range []map[string]any{{"permission_mode": "plan"}, {"model": "-bad"}} {
		if err := modesCall(t, n, id, p); err == nil {
			t.Fatalf("%v taken", p)
		}
	}
	select {
	case p := <-bus.settings:
		t.Fatalf("sent %v", p)
	default:
	}

	// Switching from gpt-x (effort=high) to acme/gpt-5-pro (levels=[low, medium], def=medium) reconciles effort.
	if err := modesCall(t, n, id, map[string]any{"model": "acme/gpt-5-pro"}); err != nil {
		t.Fatal(err)
	}
	p := <-bus.settings
	if b, _ := json.Marshal(p); string(b) != `{"conversationId":"`+appChat+`","threadSettings":{"effort":"medium","model":"acme/gpt-5-pro"}}` {
		t.Fatalf("reconciled update = %s", b)
	}
	if s := appChatRow(t, n); s.Model != "acme/gpt-5-pro" || s.Effort != "medium" || !slices.Equal(s.Efforts, []string{"low", "medium"}) {
		t.Fatalf("after model switch: model=%q effort=%q efforts=%v", s.Model, s.Effort, s.Efforts)
	}

	// Sequential SessionModelPanel two-step pick: {model} then {effort} validates against the newly picked model.
	if err := modesCall(t, n, id, map[string]any{"model": "beta/gpt-5-pro"}); err != nil {
		t.Fatal(err)
	}
	<-bus.settings
	if err := modesCall(t, n, id, map[string]any{"effort": "xhigh"}); err != nil {
		t.Fatalf("second step effort against picked model failed: %v", err)
	}
	<-bus.settings
	if s := appChatRow(t, n); s.Model != "beta/gpt-5-pro" || s.Effort != "xhigh" {
		t.Fatalf("after two-step pick: model=%q effort=%q", s.Model, s.Effort)
	}

	// A subsequent turn_context in the rollout supersedes the picked model even when effort is omitted.
	at := time.Now().Add(time.Second).UTC().Format(time.RFC3339Nano)
	appendLines(t, rollout, `{"timestamp":"`+at+`","type":"turn_context","payload":{"model":"gpt-x"}}`)
	n.mu.Lock()
	clear(n.metas)
	n.mu.Unlock()
	if s := appChatRow(t, n); s.Model != "gpt-x" {
		t.Fatalf("after later turn_context model=%q, want gpt-x", s.Model)
	}
}

func TestCodexAppEffortsReadDesktopCache(t *testing.T) {
	home := t.TempDir()
	cache := `{"models":[{"slug":"gpt-x","hidden":true,"supported_reasoning_levels":[{"effort":"low"},{"effort":"ultra"}]},{"slug":"gpt-plain","supported_reasoning_levels":[]}]}`
	if err := os.WriteFile(filepath.Join(home, "models_cache.json"), []byte(cache), 0o600); err != nil {
		t.Fatal(err)
	}
	n := remoteTestNode(t)
	if got := desktopCatalog.Efforts(home, "gpt-x"); !slices.Equal(got, []string{"low", "ultra"}) {
		t.Fatalf("stored efforts = %v", got)
	}
	if got := desktopCatalog.Efforts(home, "gpt-unlisted"); !slices.Equal(got, codexEffortLevels) {
		t.Fatalf("unknown model efforts = %v", got)
	}
	s := proto.Session{SessionID: "x", Model: "gpt-plain", Capabilities: &proto.SessionCapabilities{Send: true}}
	n.codexDesktopEffortRow(&s, codexSource{home: home}, quickMeta{model: "gpt-plain"})
	if s.Efforts != nil || s.Effort != "" {
		t.Fatalf("a model without efforts offers %v (%q)", s.Efforts, s.Effort)
	}
}
