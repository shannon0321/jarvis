package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
)

// The profile the main chat's new conversations start in (#4633): only the assistant offers it, private is stored as
// none, a provider change keeps it, and the main chat's other uses inherit it.
func TestModelConfigDirIsOfferedAndPatchedOnlyForTheAssistant(t *testing.T) {
	s, _, _ := modelService(t)
	ctx := context.Background()
	r := modelRequest(s, "GET", "", "")
	var list struct {
		Purposes []ModelPurpose `json:"purposes"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	for _, p := range list.Purposes {
		want := p.ID == "assistant"
		if got := slices.Equal(p.ConfigDirs, []string{"private", "legacy"}) && slices.Contains(p.Fields, "config_dir"); got != want {
			t.Fatalf("%s: config_dirs %v fields %v", p.ID, p.ConfigDirs, p.Fields)
		}
	}
	for _, c := range []struct {
		id, body string
		code     int
	}{
		{"agent.new", `{"revision":0,"config_dir":"legacy"}`, 400},
		{"kb", `{"revision":0,"config_dir":"legacy"}`, 400},
		{"assistant", `{"revision":0,"config_dir":"~/.claude"}`, 400},
		{"assistant", `{"revision":0,"config_dir":""}`, 400},
		{"assistant", `{"revision":0,"config_dir":"legacy"}`, 200},
		{"assistant", `{"revision":1,"provider":"launcher.claude"}`, 200}, // a provider change keeps the profile
	} {
		if r := modelRequest(s, "PATCH", c.id, c.body); r.Code != c.code {
			t.Fatalf("%s %s: %d %s", c.id, c.body, r.Code, r.Body.String())
		}
	}
	for _, id := range []string{"assistant", "schedule"} {
		if b, err := s.resolveModel(ctx, id); err != nil || b.ConfigDir != assistantConfigDirLegacy {
			t.Fatalf("%s: %+v %v", id, b, err)
		}
	}
	if b, _ := s.resolveModel(ctx, "agent.new"); b.ConfigDir != "" {
		t.Fatalf("Agents took the main chat's profile: %+v", b)
	}
	// A use of the main chat given a provider of its own (a scheduled task's) keeps the inherited profile.
	if b := mergeModel(ModelBinding{Provider: "launcher.claude", ConfigDir: assistantConfigDirLegacy}, ModelBinding{Provider: "launcher.gw"}); b.ConfigDir != assistantConfigDirLegacy {
		t.Fatalf("a provider change dropped the profile: %+v", b)
	}
	if r := modelRequest(s, "PATCH", "assistant", `{"revision":2,"config_dir":"private"}`); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	if rec, _ := s.modelRecord(ctx, "assistant"); rec.Binding.ConfigDir != "" {
		t.Fatalf("private is stored as none: %+v", rec.Binding)
	}
	if r := modelRequest(s, "PATCH", "assistant", `{"revision":3,"config_dir":"legacy"}`); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	if r := modelRequest(s, "PATCH", "assistant", `{"revision":4,"config_dir":null}`); r.Code != 200 {
		t.Fatal(r.Body.String())
	}
	if b, _ := s.resolveModel(ctx, "assistant"); b.ConfigDir != "" {
		t.Fatalf("config_dir not cleared: %+v", b)
	}
}

// A message never carries the profile, and choosing one restarts no process: it is not in the execution fingerprint.
func TestModelConfigDirIsNotSentWithMessagesNorFingerprinted(t *testing.T) {
	s, _, _ := modelService(t)
	ctx := context.Background()
	apply := func() map[string]any {
		t.Helper()
		p := map[string]any{}
		if err := s.applyModel(ctx, "assistant", p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	before := apply()
	setModel(t, s, "assistant", ModelBinding{ConfigDir: assistantConfigDirLegacy})
	after := apply()
	if _, set := after["config_dir"]; set {
		t.Fatalf("a message carried the profile: %+v", after)
	}
	if after["model_fingerprint"] != before["model_fingerprint"] {
		t.Fatal("choosing a profile changed the fingerprint")
	}
	fp := fingerprintOf(t, s, "assistant")
	setModel(t, s, "assistant", ModelBinding{})
	if again := fingerprintOf(t, s, "assistant"); again != fp {
		t.Fatal("the binding fingerprint follows the profile")
	}
}

// fingerprintOf is the fingerprint of what use id runs on now.
func fingerprintOf(t *testing.T, s *Service, id string) string {
	t.Helper()
	b, err := s.resolveModel(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return s.modelBindingFingerprint(context.Background(), b)
}

// A new conversation starts in the chosen profile unless it names its own, is a guest's or runs on another agent; a
// node too old for config_dir starts it as before.
func TestNewConversationStartsInTheMainChatsProfile(t *testing.T) {
	for _, tc := range []struct {
		name  string
		p     StartParams
		older bool
		want  any // nil: not sent
	}{
		{"chosen", StartParams{Text: "hello", Untitled: true}, false, assistantConfigDirLegacy},
		{"own", StartParams{Text: "hello", Untitled: true, ConfigDir: "~/.config/claude-assistant"}, false, "~/.config/claude-assistant"},
		{"guest", StartParams{Text: "hello", Untitled: true, GuestTools: []string{}}, false, nil},
		{"codex", StartParams{Text: "hello", Untitled: true, Launcher: "codex"}, false, nil},
		{"older node", StartParams{Text: "hello", Untitled: true}, true, nil},
		// A purpose that inherits from Agents, not the main chat, starts there too: an extension's /agent (#10859).
		{"lark.agent", StartParams{Text: "hello", Untitled: true, Purpose: "lark.agent"}, false, assistantConfigDirLegacy},
		{"lark.agent guest", StartParams{Text: "hello", Untitled: true, Purpose: "lark.agent", GuestTools: []string{}}, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeHub().withMachine()
			f.settings = &Settings{MachineID: "server"}
			f.refuseConfigDir = tc.older
			s := newTestService(t, f)
			setModel(t, s, "assistant", ModelBinding{ConfigDir: assistantConfigDirLegacy})
			if _, err := s.Start(context.Background(), tc.p); err != nil {
				t.Fatal(err)
			}
			if len(f.sends) != 1 {
				t.Fatalf("%d starts", len(f.sends))
			}
			if got := f.sends[0]["config_dir"]; got != tc.want {
				t.Fatalf("config_dir = %v, want %v", got, tc.want)
			}
		})
	}
	// A launcher whose agent the hub cannot tell (the machine's list did not come) is asked for in the profile: the node
	// refuses one before starting anything for another agent than Claude Code, and the start goes again without it, as
	// on a node too old for one (#6884).
	t.Run("codex the hub cannot tell", func(t *testing.T) {
		f := newFakeHub().withMachine()
		f.settings = &Settings{MachineID: "server"}
		f.launcherList = nil
		var asked []any // config_dir of every assistant.send, refused or not (written under f.mu)
		f.onAssistantSend = func(_ *fakeHub, p map[string]any) { asked = append(asked, p["config_dir"]) }
		s := newTestService(t, f)
		setModel(t, s, "assistant", ModelBinding{ConfigDir: assistantConfigDirLegacy})
		if _, err := s.Start(context.Background(), StartParams{Text: "hello", Untitled: true, Launcher: "codex-work"}); err != nil {
			t.Fatal(err)
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if want := []any{assistantConfigDirLegacy, nil}; !slices.Equal(asked, want) || len(f.sends) != 1 || f.sends[0]["launcher"] != "codex-work" {
			t.Fatalf("asked the node in %v, started as %v", asked, f.sends)
		}
	})
	t.Run("not chosen", func(t *testing.T) {
		f := newFakeHub().withMachine()
		f.settings = &Settings{MachineID: "server"}
		s := newTestService(t, f)
		if _, err := s.Start(context.Background(), StartParams{Text: "hello", Untitled: true}); err != nil {
			t.Fatal(err)
		}
		if got, set := f.sends[0]["config_dir"]; set {
			t.Fatalf("Persona's own profile is the node's default, nothing to send: %v", got)
		}
	})
}
