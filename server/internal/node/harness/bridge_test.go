package harness

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestContextPolicyBridgeNativeDestinations(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		hooks  ContextHooks
		window int
		choice *proto.ContextWindowChoice
		offset int
		want   string
	}{
		{"messages", MessagesContext(), 1000000, &proto.ContextWindowChoice{Tokens: 1000000, NativeModel: "fixture[1m]"}, 33000,
			`{"Model":"fixture[1m]","Argv":["--autocompact","400000"],"Env":["CLAUDE_CODE_AUTO_COMPACT_WINDOW=400000"],"Thread":null,"Preset":""}`},
		{"thread", AppServerContext(), 600000, nil, 0,
			`{"Model":"","Argv":null,"Env":null,"Thread":{"model_auto_compact_token_limit":367000,"model_context_window":600000},"Preset":""}`},
		{"acp", ACPContext(), 900000, &proto.ContextWindowChoice{Tokens: 900000, NativeSetting: "900K", UsableTokens: 786432}, 0,
			`{"Model":"","Argv":null,"Env":["AGY_CLI_AUTO_COMPACT_OVERRIDE=367000"],"Thread":null,"Preset":"900K"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bridge := NewBridge(BridgeHooks{Context: tc.hooks})
			cap := proto.ModelContextCapability{
				Contract: tc.hooks.Contract, Evidence: "fixture", Version: "1.2.3", CompactWindowOffset: tc.offset,
				AutoCompact: &proto.ContextTokenRange{Min: 100000, Max: 800000}, MeterBasis: contextpolicy.BasisTotal,
			}
			if tc.choice != nil {
				cap.Windows = []proto.ContextWindowChoice{*tc.choice}
			} else {
				cap.Window = &proto.ContextTokenRange{Min: 200000, Max: 900000}
			}
			if !bridge.SupportsContext(cap) {
				t.Fatalf("bridge rejects %+v", cap)
			}
			policy := proto.ContextPolicy{ContextWindowTokens: new(tc.window), AutoCompactTokens: new(367000)}
			binding, err := contextpolicy.Bind("fixture", "fixture", "", "revision", &cap, nil, contextpolicy.Layer{Policy: &policy})
			if err != nil {
				t.Fatal(err)
			}
			out, err := bridge.BindContext(binding)
			got, _ := json.Marshal(out)
			if err != nil || string(got) != tc.want {
				t.Fatalf("projected %s, %v", got, err)
			}
			cap.Contract = "other"
			if bridge.SupportsContext(cap) {
				t.Fatal("a catalog for another bridge contract was accepted")
			}
		})
	}
}

func TestBridgeProjectsCanonicalOutput(t *testing.T) {
	t.Parallel()
	bridge := NewBridge(BridgeHooks{
		Models: []CatalogHook[proto.LauncherModels]{func(_ context.Context, models proto.LauncherModels) (proto.LauncherModels, error) {
			models.SupportsStartEffort = true
			return models, nil
		}},
		Slash: []CatalogHook[SlashProjection]{func(_ context.Context, input SlashProjection) (SlashProjection, error) {
			input.Catalog.Commands = slices.Clone(input.Catalog.Commands)
			input.Catalog.Commands[0].ArgumentHint = "<path>"
			return input, nil
		}},
	})
	models, err := bridge.Models(t.Context(), proto.LauncherModels{})
	if err != nil || !models.SupportsStartEffort {
		t.Fatalf("model projection = %+v, %v", models, err)
	}
	commands, err := bridge.Slash(t.Context(), SlashProjection{Catalog: proto.SlashCommandCatalog{Commands: []proto.SlashCommand{{Name: "/review"}}}})
	if err != nil || commands.Commands[0].ArgumentHint != "<path>" {
		t.Fatalf("command projection = %+v, %v", commands, err)
	}
}

// A computer has several launchers of one engine: the engine's projection leaves each catalog the launcher's name.
func TestTheEnginesProjectionDoesNotRenameAWrapper(t *testing.T) {
	t.Parallel()
	for _, p := range Profiles() {
		bridge := New(p, NativeDisplay{}).Bridge()
		for launcher, want := range map[string]string{"work-wrapper": "work-wrapper", p.ID: modelcatalog.Project(p.ID, proto.LauncherModels{Agent: p.ID}).DisplayName} {
			for _, reported := range []string{"", launcher} {
				got, err := bridge.Models(t.Context(), modelcatalog.Project(launcher, proto.LauncherModels{Agent: p.ID, DisplayName: reported}))
				if err != nil || got.DisplayName != want {
					t.Errorf("%s on %s, reported as %q, is called %q, want %q (%v)", launcher, p.ID, reported, got.DisplayName, want, err)
				}
			}
		}
	}
	if own := modelcatalog.Project("claude", proto.LauncherModels{Agent: "claude"}).DisplayName; own != "Claude Code" {
		t.Errorf("plain claude is called %q", own)
	}
}

// A send into the running turn is a steer; any other, and a retry known to be unseen, goes as it came. One that names a
// way nobody has is refused, and no other call is looked at.
func TestSendMethod(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		method, delivery, want string
		refused                bool
	}{
		{"session.send", "", "session.send", false},
		{"session.send", "queue", "session.send", false},
		{"session.send", "steer", proto.MethodSessionSteer, false},
		{nodeproto.SourceSend, "steer", proto.MethodSessionSteer, false},
		{proto.MethodSessionSendUnseen, "steer", proto.MethodSessionSendUnseen, false},
		{"session.send", "interrupt_and_send", "session.send", true},
		{nodeproto.SourceSend, "interrupt_and_send", nodeproto.SourceSend, true},
		{proto.MethodSessionSendUnseen, "interrupt_and_send", proto.MethodSessionSendUnseen, true},
		{"session.modes", "interrupt_and_send", "session.modes", false},
	} {
		got, err := SendMethod(tc.method, json.RawMessage(`{"session_id":"s","delivery_mode":"`+tc.delivery+`"}`))
		if got != tc.want || errors.Is(err, ErrUnsupportedDelivery) != tc.refused {
			t.Errorf("%s with %q = %s, %v", tc.method, tc.delivery, got, err)
		}
	}
	if got, err := SendMethod("session.send", nil); got != "session.send" || err != nil {
		t.Errorf("a send without params = %s, %v", got, err)
	}
}

func TestNativeProfilesUseTheirRegisteredChannelProjections(t *testing.T) {
	t.Parallel()
	byID := map[string]Profile{}
	for _, profile := range Profiles() {
		byID[profile.ID] = profile
		if len(profile.Hooks.Models) == 0 {
			t.Errorf("%s has no model projection", profile.ID)
		}
	}
	for _, spec := range []struct {
		id, command, execution string
	}{{"claude", "/context", "terminal"}, {"codex", "/compact", "prompt"}, {"agy", "/teamwork", "prompt"}} {
		b := New(byID[spec.id], NativeDisplay{}).Bridge()
		input := SlashProjection{Catalog: proto.SlashCommandCatalog{Commands: []proto.SlashCommand{{Name: spec.command, ArgumentHint: "<path>"}}}}
		catalog, err := b.Slash(t.Context(), input)
		if err != nil || len(catalog.Commands) != 1 || catalog.Commands[0].Execution != spec.execution || catalog.Commands[0].ArgumentHint != "<path>" {
			t.Fatalf("%s: %+v, %v", spec.id, catalog, err)
		}
		input.Disabled = true
		catalog, err = b.Slash(t.Context(), input)
		if err != nil || catalog.Commands == nil || len(catalog.Commands) != 0 {
			t.Fatalf("%s disabled: %+v, %v", spec.id, catalog, err)
		}
	}
}
