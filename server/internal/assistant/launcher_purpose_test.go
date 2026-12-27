package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestAssistantLauncherModelsAreScopedAndCachedSeparately(t *testing.T) {
	f := newFakeHub().withMachine()
	s := newTestService(t, f)
	f.answerNode(assistantwire.DeviceLaunchersModels, func(_ string, raw json.RawMessage) (any, error) {
		var p struct{ Purpose string }
		_ = json.Unmarshal(raw, &p)
		model := "provider-model"
		if p.Purpose == "assistant" {
			model = "shell-model"
		}
		return proto.LauncherModels{Agent: "claude", Models: []proto.AgentModel{{ID: model}}}, nil
	})
	for _, purpose := range []string{"", "assistant", ""} {
		want := "provider-model"
		if purpose == "assistant" {
			want = "shell-model"
		}
		r := request(s, "GET", "/api/v1/machines/server/launchers/claude/models?purpose="+purpose, "")
		if r.Code != 200 || !strings.Contains(r.Body.String(), want) {
			t.Fatalf("%s: %d %s", purpose, r.Code, r.Body.String())
		}
		ctx := withLauncherPurpose(context.Background(), purpose)
		catalog, _ := s.askLauncherModels(ctx, "server", "claude", false)
		if len(catalog.Models) != 1 || catalog.Models[0].ID != want {
			t.Fatalf("%s catalog: %v", purpose, catalog.Models)
		}
	}
}

func TestAgentLauncherModelsPassExplicitHost(t *testing.T) {
	f := newFakeHub().withMachine()
	s := newTestService(t, f)
	f.answerNode(assistantwire.DeviceLaunchersModels, func(_ string, raw json.RawMessage) (any, error) {
		var params map[string]any
		if err := json.Unmarshal(raw, &params); err != nil {
			return nil, err
		}
		model := "default-model"
		switch params["host"] {
		case proto.EngineHerdr:
			model = "pane-model"
		case "agy":
			model = "companion-model"
		}
		if params["purpose"] == "assistant" && params["host"] != nil {
			t.Error("assistant catalog has an engine host")
		}
		return proto.LauncherModels{Agent: "agy", Models: []proto.AgentModel{{ID: model}}}, nil
	})
	for _, tc := range []struct{ query, want string }{
		{"", "default-model"},
		{"?host=herdr", "pane-model"},
		{"?host=agy", "companion-model"},
		{"", "default-model"},
		{"?purpose=assistant&host=herdr", "default-model"},
		{"?purpose=assistant&host=agy", "default-model"},
	} {
		r := request(s, "GET", "/api/v1/machines/server/launchers/agy/models"+tc.query, "")
		if r.Code != 200 || !strings.Contains(r.Body.String(), tc.want) {
			t.Fatalf("%q: %d %s, want %s", tc.query, r.Code, r.Body.String(), tc.want)
		}
	}
}

func TestPickerRefreshWaitsForAColdWrapper(t *testing.T) {
	synctest.Test(t, testSlowPickerRefresh)
}

func testSlowPickerRefresh(t *testing.T) {
	f := newFakeHub().withMachine()
	f.ownModels = true
	s := newTestService(t, f)
	s.models.picker = modelcatalog.NewCache("", time.Now, t.Logf)
	f.answerNode(assistantwire.DeviceLaunchersModels, func(_ string, raw json.RawMessage) (any, error) {
		var p struct{ Refresh bool }
		if err := json.Unmarshal(raw, &p); err != nil || !p.Refresh {
			t.Errorf("node models request = %s, err = %v", raw, err)
		}
		time.Sleep(28 * time.Second)
		return proto.LauncherModels{Agent: "claude", Models: []proto.AgentModel{{ID: "example-model"}}}, nil
	})
	r := request(s, "GET", "/api/v1/machines/server/launchers/wrapped/models?refresh=1", "")
	if r.Code != 200 || !strings.Contains(r.Body.String(), "example-model") {
		t.Fatalf("slow refresh: %d %s", r.Code, r.Body.String())
	}
}

func TestPickerRestoresWrappedCatalogAndForcesRefresh(t *testing.T) {
	f := newFakeHub().withMachine()
	s := newTestService(t, f)
	dir := t.TempDir()
	s.models.picker = modelcatalog.NewCache(dir, time.Now, t.Logf)
	f.answerNode(assistantwire.DeviceLaunchersModels, func(_ string, _ json.RawMessage) (any, error) {
		return proto.LauncherModels{Agent: "claude", Models: []proto.AgentModel{{ID: "opus", Name: "Opus", Resolved: "claude-opus-5-5"}}}, nil
	})
	const route = "/api/v1/machines/server/launchers/wrapped/models"
	check := func() {
		t.Helper()
		r := request(s, "GET", route, "")
		if r.Code != 200 || !strings.Contains(r.Body.String(), "claude-opus-5-5") || !strings.Contains(r.Body.String(), "Opus 5.5") {
			t.Fatalf("picker: %d %s", r.Code, r.Body.String())
		}
	}
	check()
	s.models.picker = modelcatalog.NewCache(dir, time.Now, t.Logf)
	f.answerNode(assistantwire.DeviceLaunchersModels, func(_ string, _ json.RawMessage) (any, error) {
		return nil, errors.New("fixture temporarily unavailable")
	})
	check()
	if r := request(s, "GET", route+"?refresh=1", ""); r.Code != 502 {
		t.Fatalf("forced refresh: %d %s", r.Code, r.Body.String())
	}
	check()
}

func TestAssistantLauncherCheckPassesPurposeToNode(t *testing.T) {
	f := newFakeHub().withMachine()
	s := newTestService(t, f)
	f.answerNode(assistantwire.DeviceLaunchersCheck, func(_ string, raw json.RawMessage) (any, error) {
		var p struct{ Purpose string }
		_ = json.Unmarshal(raw, &p)
		return proto.LauncherCheck{OK: true, Answer: "checked:" + p.Purpose}, nil
	})
	for _, purpose := range []string{"assistant", ""} {
		r := request(s, "POST", "/api/v1/launchers/claude/check?machine=server&purpose="+purpose, "")
		if r.Code != 200 || !strings.Contains(r.Body.String(), `"answer":"checked:`+purpose+`"`) {
			t.Fatalf("%s: %d %s", purpose, r.Code, r.Body.String())
		}
	}
}

func TestAssistantFollowupKeepsModelFromAssistantCatalog(t *testing.T) {
	ctx := context.Background()
	f := newFakeHub().withMachine()
	f.launcherList = []proto.Launcher{{Name: "claude"}, {Name: "shared", Source: "zshrc"}}
	f.setSessions("server", proto.Session{SessionID: "side", Launcher: "shared", Model: "shell-model", Assistant: true})
	s := newTestService(t, f)
	f.answerNode(assistantwire.DeviceLaunchersModels, func(_ string, raw json.RawMessage) (any, error) {
		var p struct{ Purpose string }
		_ = json.Unmarshal(raw, &p)
		model := "engine-model"
		if p.Purpose == "assistant" {
			model = "shell-model"
		}
		return proto.LauncherModels{Agent: "claude", Models: []proto.AgentModel{{ID: model}}}, nil
	})
	// Visiting New Agent first must not poison a conversation's carried model on its next ordinary message.
	if !catalogOffers(s, ctx, "server", "shared", "engine-model") {
		t.Fatal("Agent catalog was not primed")
	}
	p, err := s.SendParams(ctx, SendParams{MachineID: "server", SessionID: "side", Params: map[string]any{"text": "Continue"}})
	if err != nil || p["launcher"] != "shared" || p["model"] != "shell-model" {
		t.Fatalf("follow-up lost its assistant model: %v (%v)", p, err)
	}
}

func TestAssistantLauncherResolutionUsesScopedCatalog(t *testing.T) {
	for _, primeAgent := range []bool{false, true} {
		name := "without_agent_cache"
		if primeAgent {
			name = "with_agent_cache"
		}
		t.Run(name, func(t *testing.T) {
			f := newFakeHub().withMachine()
			s := newTestService(t, f)
			f.answerNode(assistantwire.DeviceLaunchersModels, func(_ string, raw json.RawMessage) (any, error) {
				var p struct{ Purpose string }
				_ = json.Unmarshal(raw, &p)
				model := "engine-model"
				if p.Purpose == "assistant" {
					model = "shell-model"
				}
				return proto.LauncherModels{Agent: "claude", Models: []proto.AgentModel{{ID: "default", Resolved: model, Default: true}}}, nil
			})
			if primeAgent {
				s.askLauncherModels(context.Background(), "server", "shared", false)
			}
			aliases, model := s.launcherModelResolution(withLauncherPurpose(context.Background(), "assistant"), "server", "shared")
			if model != "shell-model" || aliases["default"] != "shell-model" {
				t.Fatalf("assistant resolution reused another purpose: aliases=%v default=%q", aliases, model)
			}
		})
	}
}

func TestAssistantReadinessChecksAssistantExecution(t *testing.T) {
	f := newFakeHub().withMachine()
	s := newTestService(t, f)
	f.answerNode(assistantwire.DeviceLaunchersCheck, func(_ string, raw json.RawMessage) (any, error) {
		var p struct{ Purpose string }
		_ = json.Unmarshal(raw, &p)
		model := "engine-model"
		if p.Purpose == "assistant" {
			model = "shell-model"
		}
		return proto.LauncherCheck{OK: true, Model: model}, nil
	})
	got := s.readinessProbe(context.Background(), "server", s.settings(context.Background()))
	if got == nil || got.Model != "shell-model" {
		t.Fatalf("assistant readiness tested a different process: %+v", got)
	}
}

func TestAssistantReadinessReplyUsesAssistantAliases(t *testing.T) {
	f := newFakeHub().withMachine()
	s := newTestService(t, f)
	f.answerNode(assistantwire.DeviceLaunchersModels, func(_ string, raw json.RawMessage) (any, error) {
		var p struct{ Purpose string }
		_ = json.Unmarshal(raw, &p)
		model := "engine-model"
		if p.Purpose == "assistant" {
			model = "shell-model"
		}
		return proto.LauncherModels{Agent: "claude", Models: []proto.AgentModel{{ID: "default", Resolved: model, Default: true}}}, nil
	})
	ctx := context.Background()
	s.askLauncherModels(ctx, "server", "shared", false)
	sess := proto.Session{Launcher: "shared", Model: "shell-model", Status: proto.StatusDone, State: proto.StateIdle, LastText: "Completed", UpdatedAt: time.Now()}
	binding := ModelBinding{Provider: "launcher.shared", Model: "default"}
	if !s.readinessReplySucceeded(ctx, "server", "shared", sess, binding, "binding", nil) {
		t.Fatal("the assistant's default alias did not recognize its own completed reply")
	}
	sess.Model = "engine-model"
	if s.readinessReplySucceeded(ctx, "server", "shared", sess, binding, "binding", nil) {
		t.Fatal("another execution catalog's reply validated the assistant")
	}
}

func catalogOffers(s *Service, ctx context.Context, machine, launcher, model string) bool {
	catalog, err := s.askLauncherModels(ctx, machine, launcher, false)
	return err == nil && listsModel(catalog, model)
}
