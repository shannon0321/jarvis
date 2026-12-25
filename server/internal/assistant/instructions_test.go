package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/rulefiles"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The CLAUDE.md of the assistant is written on the assistant's machine right after the hub
// starts, again only when what they say changes, and not while the machine is offline (refreshInstructions).
func TestRefreshInstructions(t *testing.T) {
	ctx := context.Background()
	f := spaceHub()
	f.devices[0].Online = true
	s := newTestService(t, f)
	setSettings(t, s, func(v *Settings) { v.MachineID = "server" })

	s.refreshInstructions(ctx)
	if len(f.prepared) != 1 || f.prepared[0]["dir"] != s.assistantRel() {
		t.Fatalf("after start: %v", f.prepared)
	}
	s.refreshInstructions(ctx)
	if len(f.prepared) != 1 {
		t.Fatalf("unchanged, written again: %d", len(f.prepared))
	}
	// What the machine has is not what this hub renders (an older hub's prompts): only that one is written.
	s.ruleFiles.Remember("server\x00"+s.assistantRel(), rulefiles.Given{MD: "old prompt"})
	s.refreshInstructions(ctx)
	if len(f.prepared) != 2 || f.prepared[1]["dir"] != s.assistantRel() {
		t.Fatalf("changed: %v", f.prepared[1:])
	}
	// A conversation started in between writes it too and counts as written.
	if _, err := s.prepare(ctx, "server"); err != nil {
		t.Fatal(err)
	}
	s.refreshInstructions(ctx)
	if len(f.prepared) != 3 {
		t.Fatalf("after prepare: %d", len(f.prepared))
	}

	off := spaceHub() // Online false
	s = newTestService(t, off)
	setSettings(t, s, func(v *Settings) { v.MachineID = "server" })
	s.refreshInstructions(ctx)
	if len(off.prepared) != 0 {
		t.Fatalf("offline machine: %v", off.prepared)
	}
}

// The assistant's own space asks for the extensions' instructions with the digest of the hub's own part, so their data
// instructions can ride along when it changes.
func TestPluginInstructionsBaseDigest(t *testing.T) {
	ctx := context.Background()
	f := spaceHub()
	f.devices[0].Online = true
	var asked []string
	f.answerApp(AppPlugins, PluginsAssistant, func(params json.RawMessage) (any, error) {
		var a struct {
			Base string `json:"base_digest"`
		}
		_ = json.Unmarshal(params, &a)
		asked = append(asked, a.Base)
		return map[string]any{"instructions": "\n\n<!-- plugin notes (data) -->\nExtension words.\n", "skills": nil}, nil
	})
	s := newTestService(t, f)
	setSettings(t, s, func(v *Settings) { v.MachineID = "server" })
	s.refreshInstructions(ctx)
	if len(asked) != 1 || len(asked[0]) != 32 {
		t.Fatalf("base digests asked with: %q", asked)
	}
	if len(f.prepared) != 1 {
		t.Fatalf("%v", f.prepared)
	}
	main, _ := f.prepared[0]["rules_md"].(string)
	if !strings.HasSuffix(main, "Extension words.\n") {
		t.Fatalf("main ends with the extension's part:\n%q", main[max(0, len(main)-80):])
	}
}

// skillsNode is the manager with one plugin skill and the assistant's machine it goes to. The manager sends a
// machine the skill's files once, and again after plugins.skills_need (extmgr extensionSkillsFor); the node keeps the
// files it gets and says which skills given without them it does not have (assistantskills.ApplyPlugins).
type skillsNode struct {
	digest   string           // the skill's digest on the hub now (an extension upgrade changes it)
	sent     string           // the digest whose files the manager last sent ("": none, or asked for again)
	has      string           // the digest whose files the node has ("": none)
	prepares []skillsPrepared // the node's assistant.prepare calls
}

// skillsPrepared is one assistant.prepare: its directory, and whether the skill came with its files.
type skillsPrepared struct {
	dir   string
	files bool
}

func newSkillsNode(f *fakeHub, digest string) *skillsNode {
	n := &skillsNode{digest: digest}
	f.answerApp(AppPlugins, PluginsAssistant, func(json.RawMessage) (any, error) {
		skill := map[string]any{"name": "notes", "plugin": "ext", "digest": n.digest}
		if n.sent != n.digest {
			n.sent = n.digest
			skill["files"] = map[string][]byte{"SKILL.md": []byte("notes " + n.digest)}
		}
		return map[string]any{"instructions": "", "skills": []any{skill}}, nil
	})
	f.answerApp(AppPlugins, PluginsSkillsNeed, func(params json.RawMessage) (any, error) {
		var a struct {
			Names []string `json:"names"`
		}
		_ = json.Unmarshal(params, &a)
		if slices.Contains(a.Names, "notes") {
			n.sent = ""
		}
		return map[string]any{}, nil
	})
	f.answerNode(DeviceAssistantPrepare, func(_ string, params json.RawMessage) (any, error) {
		var a struct {
			Dir    string `json:"dir"`
			Skills []struct {
				Name   string            `json:"name"`
				Digest string            `json:"digest"`
				Files  map[string][]byte `json:"files"`
			} `json:"plugin_skills"`
		}
		if err := json.Unmarshal(params, &a); err != nil {
			return nil, err
		}
		p, need := skillsPrepared{dir: a.Dir}, []string{}
		for _, sk := range a.Skills {
			switch {
			case sk.Files != nil:
				n.has, p.files = sk.Digest, true
			case sk.Digest != n.has:
				need = append(need, sk.Name)
			}
		}
		n.prepares = append(n.prepares, p)
		return map[string]any{"cwd": "/home/me/" + a.Dir, "plugin_skills_need": need}, nil
	})
	return n
}

// A plugin skill an extension upgrade changes reaches the assistant's machine on the next refresh though the
// CLAUDE.md stays the same: its files go to the node. The files used to be dropped, as the CLAUDE.md had not changed, and the machine kept the old skill.
func TestRefreshInstructionsSkillChanged(t *testing.T) {
	ctx := context.Background()
	f := spaceHub()
	f.devices[0].Online = true
	n := newSkillsNode(f, "v1")
	s := newTestService(t, f)
	setSettings(t, s, func(v *Settings) { v.MachineID = "server" })
	mainDir := s.assistantRel()

	s.refreshInstructions(ctx)
	s.refreshInstructions(ctx)
	if want := []skillsPrepared{{mainDir, true}}; !slices.Equal(n.prepares, want) || n.has != "v1" {
		t.Fatalf("after start: %v, the node has %q", n.prepares, n.has)
	}
	n.digest = "v2"
	s.refreshInstructions(ctx)
	if want := []skillsPrepared{{mainDir, true}}; !slices.Equal(n.prepares[1:], want) || n.has != "v2" {
		t.Fatalf("after the upgrade: %v, the node has %q", n.prepares[1:], n.has)
	}
	s.refreshInstructions(ctx)
	if len(n.prepares) != 2 {
		t.Fatalf("unchanged, prepared again: %v", n.prepares[2:])
	}
}

// A plugin skill the node says it does not have (plugin_skills_need) comes with the next refresh, whichever space's
// directory found it missing, and that directory is prepared again once the files are there. The files sent again
// used to be dropped by the next refresh too, as nothing in the CLAUDE.md had changed.
func TestRefreshInstructionsSkillsNeed(t *testing.T) {
	ctx := context.Background()
	f := spaceHub()
	f.devices[0].Online = true
	n := newSkillsNode(f, "v1")
	s := newTestService(t, f)
	setSettings(t, s, func(v *Settings) { v.MachineID = "server" })
	mainDir := s.assistantRel()
	s.refreshInstructions(ctx)

	for _, c := range []struct {
		space string
		want  []skillsPrepared // the conversation's start, then the refresh's
	}{
		{"", []skillsPrepared{{mainDir, false}, {mainDir, true}}},
	} {
		n.has = "" // the machine lost its plugin skills (a new data directory)
		from := len(n.prepares)
		// A conversation starts in the space, and the node says it lacks the skill.
		if _, err := s.prepareSpace(ctx, "server", c.space); err != nil {
			t.Fatal(err)
		}
		s.refreshInstructions(ctx)
		if got := n.prepares[from:]; !slices.Equal(got, c.want) || n.has != "v1" {
			t.Fatalf("space %q: %v, the node has %q", c.space, got, n.has)
		}
	}
}

func TestSharedPluginInstructionsFollowTheMainSessionCatalog(t *testing.T) {
	s, f := ruleService(t, &memStore{})
	main := proto.Session{SessionID: ruleMain, Assistant: true, Capabilities: &proto.SessionCapabilities{Harness: &proto.HarnessCapabilities{PersonaMcp: true}}}
	f.setSessions("server", main)
	s.devs.(ruleDevs).setSessions("server", []proto.Session{main})
	ext := &toolsExt{}
	s.SetExtensions(ext)
	ext.set("example_lookup")
	f.answerApp(AppPlugins, PluginsAssistant, func(raw json.RawMessage) (any, error) {
		var p struct {
			Tools []string `json:"available_tools"`
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
		md := ""
		if slices.Contains(p.Tools, "example_lookup") {
			md = "\n\n<!-- plugin example -->\nUse example_lookup."
		}
		return map[string]any{"instructions": md, "skills": nil}, nil
	})

	s.refreshInstructions(t.Context())
	if got := ruleTexts(t, s, f); !strings.Contains(got, "<!-- plugin example -->") {
		t.Fatal("the plugin's tool is offered in the main session")
	}
	ext.set()
	if _, err := s.SendParams(t.Context(), SendParams{MachineID: "server", SessionID: ruleMain}); err != nil {
		t.Fatal(err)
	}
	if got := ruleTexts(t, s, f); strings.Contains(got, "<!-- plugin example -->") {
		t.Fatal("main resume kept the prompt of a tool the session could not discover")
	}
	ext.set("example_lookup")
	main.Capabilities = nil
	f.setSessions("server", main)
	s.devs.(ruleDevs).setSessions("server", []proto.Session{main})
	s.refreshInstructions(t.Context())
	if got := ruleTexts(t, s, f); strings.Contains(got, "<!-- plugin example -->") {
		t.Fatal("the session has no verified Persona MCP registration")
	}
	setSettings(t, s, func(v *Settings) { v.Main = "" })
	s.refreshInstructions(t.Context())
	if got := ruleTexts(t, s, f); strings.Contains(got, "<!-- plugin example -->") {
		t.Fatal("the global catalog was used without a known main session")
	}
}
