package node

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestAssistantServiceTierRefusesBeforeNormalization(t *testing.T) {
	for _, tc := range []struct {
		name, id, code string
		guest          bool
	}{
		{name: "a resumed guest cannot lose the tier with its options", id: testThread, code: "assistant_service_tier_start_only", guest: true},
		{name: "a non-Codex start is coded and never spawns", code: "assistant_service_tier_unsupported"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := codexTestNode(t)
			probedLaunchers(t, map[string]string{"claude": "claude"})
			withFakeHub(t, n)
			if tc.guest {
				n.state.Put(tc.id, sessions.Record{Launcher: "claude", Guest: []string{"lark_agent_reply"}})
			}
			id, err := n.assistantSend(context.Background(), tc.id, t.TempDir(), "claude", "hello", nil, proto.ModeBypass, "",
				modelExecution{ServiceTier: "priority"})
			if id != "" || refusalCode(err) != tc.code {
				t.Fatalf("start: id %q code %q err %v, want %q", id, refusalCode(err), err, tc.code)
			}
			n.mu.Lock()
			processes := len(n.procs)
			n.mu.Unlock()
			if processes != 0 {
				t.Fatalf("refused request spawned %d processes", processes)
			}
		})
	}
}

func TestCodexAssistantSpeed(t *testing.T) {
	n := codexTestNode(t)
	p, c, f := newFakeCodex(t, n, t.TempDir())
	f.results["thread/start"] = map[string]any{
		"thread": map[string]any{"id": testThread},
		"model":  "example", "serviceTier": "default",
	}
	f.results["model/list"] = map[string]any{"data": []any{map[string]any{
		"model": "example", "id": "alias",
		"serviceTiers": []proto.ServiceTier{{ID: "priority", Name: "Fast"}},
	}}}
	if err := c.start(context.Background(), "", p.cwd, false); err != nil {
		t.Fatal(err)
	}
	n.mu.Lock()
	n.procs[testThread] = p
	n.mu.Unlock()
	waitFor(t, "assistant speed tiers loaded", func() bool {
		rows := n.assistantSessions()
		return len(rows) == 1 && rows[0].ServiceTier == "default" && len(rows[0].ServiceTiers) == 2
	})
	_, err := n.handle(context.Background(), "session.speed", json.RawMessage(`{"session_id":"`+testThread+`","service_tier":"priority"}`))
	if err != nil {
		t.Fatal(err)
	}
	requests := f.sent("thread/settings/update")
	if len(requests) != 1 {
		t.Fatalf("speed requests: %v", requests)
	}
	var params map[string]any
	if err := json.Unmarshal(requests[0].Params, &params); err != nil {
		t.Fatal(err)
	}
	if len(params) != 2 || params["serviceTier"] != "priority" || params["threadId"] != testThread {
		t.Fatalf("speed changed other settings: %v", params)
	}
	row := proto.Session{Model: "example"}
	c.speedRow(&row)
	if row.ServiceTier != "priority" {
		t.Fatal("Fast was not acknowledged")
	}
	c.notification("thread/settings/updated", json.RawMessage(`{"threadId":"`+testThread+`","threadSettings":{"model":"example","serviceTier":null}}`))
	c.speedRow(&row)
	if row.ServiceTier != "default" {
		t.Fatal("native Standard was not synchronized")
	}
	f.mu.Lock()
	f.errors = map[string]string{"thread/settings/update": "speed unavailable"}
	f.mu.Unlock()
	if err := c.setSpeed(context.Background(), "priority"); err == nil {
		t.Fatal("native refusal became success")
	}
	c.speedRow(&row)
	if row.ServiceTier != "default" {
		t.Fatal("refused speed was advertised")
	}
}

func TestAssistantStartSpeedRequiresNativeAcknowledgement(t *testing.T) {
	for _, tier := range []string{"default", "priority"} {
		n := codexTestNode(t)
		p, c, f := newFakeCodex(t, n, t.TempDir())
		p.model.ServiceTier = "priority"
		f.results["thread/start"] = map[string]any{"thread": map[string]string{"id": testThread}, "model": "example", "serviceTier": tier}
		f.results["model/list"] = json.RawMessage(`{"data":[{"id":"example","serviceTiers":[{"id":"priority","name":"Fast"}]}]}`)
		err := c.start(t.Context(), "", p.cwd, false)
		if (err == nil) != (tier == "priority") {
			t.Fatalf("acknowledged %q: %v", tier, err)
		}
		var start struct{ ServiceTier string }
		if json.Unmarshal(f.sent("thread/start")[0].Params, &start) != nil || start.ServiceTier != "priority" || p.model.ServiceTier != "" {
			t.Fatalf("start tier %q, retained %q", start.ServiceTier, p.model.ServiceTier)
		}
	}
}

func TestCodexAssistantStartSkipsOrDefersModelList(t *testing.T) {
	t.Run("omitted serviceTier skips model/list completely", func(t *testing.T) {
		n := codexTestNode(t)
		p, c, f := newFakeCodex(t, n, t.TempDir())
		f.results["thread/start"] = map[string]any{
			"thread": map[string]any{"id": testThread},
			"model":  "custom-gateway-model",
		}
		if err := c.start(t.Context(), "", p.cwd, false); err != nil {
			t.Fatal(err)
		}
		if got := f.sent("model/list"); len(got) != 0 {
			t.Fatalf("start without serviceTier called model/list %d times, want 0", len(got))
		}
	})

	for _, tc := range []struct {
		name string
		tier any
	}{
		{name: "null serviceTier (Standard) loads model/list asynchronously without blocking start", tier: nil},
		{name: "default serviceTier loads model/list asynchronously without blocking start", tier: "default"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n := codexTestNode(t)
			p, c, f := newFakeCodex(t, n, t.TempDir())
			release := make(chan struct{})
			t.Cleanup(func() {
				select {
				case <-release:
				default:
					close(release)
				}
			})
			f.wait = map[string]<-chan struct{}{"model/list": release}
			f.results["thread/start"] = map[string]any{
				"thread": map[string]any{"id": testThread},
				"model":  "example", "serviceTier": tc.tier,
			}
			f.results["model/list"] = map[string]any{"data": []any{map[string]any{
				"model": "example", "serviceTiers": []proto.ServiceTier{{ID: "priority", Name: "Fast"}},
			}}}
			// c.start must return immediately even while model/list is still blocked.
			if err := c.start(t.Context(), "", p.cwd, false); err != nil {
				t.Fatal(err)
			}
			close(release)
			waitFor(t, "async speed tiers populate", func() bool {
				var row proto.Session
				row.Model = "example"
				c.speedRow(&row)
				return row.ServiceTier == "default" && len(row.ServiceTiers) == 2
			})
		})
	}
}
