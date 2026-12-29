package node

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestRuntimeSendReplaysTheNegotiatedSettingsAndReceipt(t *testing.T) {
	for _, tc := range []struct {
		name, driver string
		advertised   *bool
		inline       bool
		receipt      string
		queued, sent bool
	}{
		{"legacy", "agy", nil, true, `{}`, false, false},
		{"explicit false", "agy", new(false), false, `{"queued":true}`, true, false},
		{"accepted", "agy", new(true), true, `{"accepted":true}`, false, false},
		{"unfamiliar", "fixture", new(true), true, `{"accepted":true,"delivered":"sent"}`, false, true},
		{"queued", "fixture", new(true), true, `{"accepted":true,"queued":true}`, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n, home := testNode(t)
			n.runtimes = newRuntimeRegistry()
			var calls []string
			h := switchRuntimeFixture(t, n, tc.driver, func(method string, p map[string]any) (any, error) {
				calls = append(calls, method)
				if method == "session.modes" || tc.inline {
					if p["model"] != "selected" || p["effort"] != "high" {
						t.Errorf("%s lost settings: %v", method, p)
					}
				} else if p["model"] != nil || p["effort"] != nil {
					t.Errorf("settings applied twice: %v", p)
				}
				if method == "session.send" {
					if p["client_msg_id"] != "stable" || p["text"] != "Continue" {
						t.Errorf("wrong input: %v", p)
					}
					return json.RawMessage(tc.receipt), nil
				}
				return nil, nil
			})
			h.builtinAgy = tc.driver == "agy"
			hello := h.hello
			hello.Caps.SendModelSettings = tc.advertised
			hello.Caps.Model, hello.Caps.Modes = true, true
			if _, err := n.runtimes.hello(h, hello, nil); err != nil {
				t.Fatal(err)
			}
			n.runtimes.setSessions(h, []proto.Session{{SessionID: "conversation", Cwd: home, Status: proto.StatusWorking}})
			for attempt := range 2 {
				res, err := request(t, n, "session.send", map[string]any{
					"session_id": "conversation", "text": "Continue", "client_msg_id": "stable",
					"agent_send_settings": true, "model": "selected", "effort": "high",
				})
				if err != nil || res["ok"] != true || (res["queued"] == true) != tc.queued ||
					(res["delivered"] == "sent") != tc.sent || res["input_receipt"] != nil || res["accepted"] != nil {
					t.Errorf("attempt %d: %v, %v", attempt+1, res, err)
				}
			}
			want := []string{"session.send"}
			if !tc.inline {
				want = []string{"session.modes", "session.send"}
			}
			if !slices.Equal(calls, want) {
				t.Fatalf("calls = %v, want %v", calls, want)
			}
		})
	}
}

func TestRuntimeSwitchChecksAndUsesTheDestinationSendContract(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		send, inline, modes, priority bool
		effort                        string
		refuse                        bool
	}{
		{"inline", true, true, false, true, "high", false},
		{"modes", true, false, true, false, "high", false},
		{"no settings", true, false, false, false, "high", true},
		{"no send", false, true, false, false, "high", true},
		{"bad effort", true, true, false, true, "not valid", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			n, cwd := testNode(t)
			n.runtimes = newRuntimeRegistry()
			n.runtimeHost = &RuntimeHost{reg: n.runtimes, autoCompanions: true}
			n.setManaged([]proto.ManagedLauncher{{Name: "claude-relay", Agent: "claude", BaseURL: "https://example.com/v1"}})
			row := proto.Session{SessionID: identity.NewUUID(), Agent: "codex", Launcher: "codex", Cwd: cwd,
				StartedByPersona: true, Status: proto.StatusOffline, Capabilities: &proto.SessionCapabilities{
					StopCause: proto.StopIdle,
					Harness:   &proto.HarnessCapabilities{LauncherSwitchPolicy: proto.LauncherSwitchPolicyResume, EngineHandoffTarget: "claude"},
				}}
			var closed, started, settings, sends int
			var dest string
			source := switchRuntimeFixture(t, n, "codex", func(method string, p map[string]any) (any, error) {
				switch method {
				case "session.items":
					return map[string]any{"items": []proto.Item{}}, nil
				case "session.close":
					closed++
					return nil, nil
				default:
					t.Errorf("unexpected source call %s", method)
					return nil, &rpc.Error{Code: "unsupported"}
				}
			})
			source.hello.Caps.PriorityInput = !tc.priority
			source.hello.Caps.SendModelSettings = new(!tc.inline)
			target := switchRuntimeFixture(t, n, "claude", func(method string, p map[string]any) (any, error) {
				switch method {
				case "session.start":
					started++
					dest = str(p["session_id"])
					return map[string]any{"session": proto.Session{SessionID: dest, Agent: "claude",
						Launcher: str(p["launcher"]), Cwd: cwd, StartedByPersona: true, Status: proto.StatusIdle}}, nil
				case "session.modes", "session.send":
					if p["session_id"] != dest {
						t.Errorf("wrong destination: %v", p)
					}
					if method == "session.modes" || tc.inline {
						settings++
						if p["model"] != "selected" || p["effort"] != tc.effort {
							t.Errorf("settings: %v", p)
						}
					} else if p["model"] != nil || p["effort"] != nil {
						t.Errorf("duplicate settings: %v", p)
					}
					if method == "session.modes" {
						return nil, nil
					}
					sends++
					if p["client_msg_id"] != "stable" || !strings.HasSuffix(str(p["text"]), "Continue") ||
						(p["supervision_delivery"] == true) != tc.priority {
						t.Errorf("client=%v priority=%v want %v", p["client_msg_id"], p["supervision_delivery"], tc.priority)
					}
					return map[string]any{"queued": true}, nil
				}
				return nil, &rpc.Error{Code: "unsupported"}
			})
			target.hello.Caps.Send, target.hello.Caps.PriorityInput = tc.send, tc.priority
			target.hello.Caps.SendModelSettings = &tc.inline
			target.hello.Caps.Modes, target.hello.Caps.Model = tc.modes, tc.modes
			n.runtimes.setSessions(source, []proto.Session{row})
			if _, err := request(t, n, "session.modes", map[string]any{"session_id": row.SessionID, "launcher": "claude-relay", "from": "codex"}); err != nil {
				t.Fatal(err)
			}
			send := map[string]any{
				"session_id": row.SessionID, "client_msg_id": "stable", "text": "Continue", "apply_switch": true,
				"agent_send_settings": true, "model": "selected", "effort": tc.effort,
				"message_source": proto.MessageSource{Kind: proto.SourceSupervision},
			}
			for attempt := range 2 {
				res, err := request(t, n, "session.send", send)
				if tc.refuse {
					if err == nil || maybeDelivered(err) || closed+started+settings+sends != 0 {
						t.Errorf("refusal = %v, close/start/settings/send = %d/%d/%d/%d", err, closed, started, settings, sends)
					}
					return
				}
				if err != nil || dest == "" || dest == row.SessionID || res["session_id"] != dest ||
					res["queued"] != true || res["delivered"] != nil || res["input_receipt"] != nil {
					t.Errorf("attempt %d: %v, %v", attempt+1, res, err)
				}
			}
			if closed != 1 || started != 1 || settings != 1 || sends != 1 {
				t.Fatalf("close/start/settings/send = %d/%d/%d/%d", closed, started, settings, sends)
			}
		})
	}
}

func TestAssistantRuntimeReplaysQueueWithoutClaimingApplication(t *testing.T) {
	n, hub := runtimeNode(t)
	assistantHub(hub)
	host := dialRuntime(t, n, assistantRuntimeHello())
	id := startedAssistant(t, n, host)
	host.mu.Lock()
	host.answer = func(method string, raw json.RawMessage) (any, error) {
		if method == "session.send" {
			var p map[string]any
			if json.Unmarshal(raw, &p) != nil || p["client_msg_id"] != "queued" || p["assistant"] != true {
				t.Errorf("assistant input %s", raw)
			}
			return map[string]bool{"accepted": true, "queued": true}, nil
		}
		return nil, nil
	}
	host.mu.Unlock()
	for attempt := range 2 {
		var res map[string]any
		err := hub.nodePeer.Call(t.Context(), "session.send", map[string]any{"session_id": id, "text": "Continue", "client_msg_id": "queued", "origin_known": true}, &res)
		if err != nil || res["queued"] != true || res["ok"] != true || res["input_receipt"] != nil || res["delivered"] != nil {
			t.Errorf("attempt %d: %v, %v", attempt+1, res, err)
		}
	}
	if calls := host.got("session.send"); len(calls) != 2 {
		t.Errorf("want first input and one queued input, got %d calls", len(calls))
	}
}

func TestRuntimeQueuedReceiptOutlivesTheConnection(t *testing.T) {
	n, home := testNode(t)
	n.runtimes = newRuntimeRegistry()
	sends := 0
	h := switchRuntimeFixture(t, n, "fixture", func(method string, p map[string]any) (any, error) {
		sends++
		if method != "session.send" || p["client_msg_id"] != "first" {
			t.Errorf("unexpected %s %v", method, p)
		}
		return map[string]bool{"queued": true}, nil
	})
	n.runtimes.setSessions(h, []proto.Session{
		{SessionID: "conversation", Cwd: home, Status: proto.StatusWorking},
		{SessionID: "other", Cwd: home, Status: proto.StatusIdle},
	})
	send := func(id, client string) (map[string]any, error) {
		return request(t, n, "session.send", map[string]any{"session_id": id, "client_msg_id": client, "text": "Continue"})
	}
	for attempt := range 2 {
		res, err := send("conversation", "first")
		if err != nil || res["ok"] != true || res["queued"] != true || res["delivered"] != nil || sends != 1 {
			t.Errorf("attempt %d: %v, %v, sends=%d", attempt+1, res, err, sends)
		}
		if attempt == 0 {
			n.runtimes.remove(h)
		}
	}
	if _, err := send("conversation", "next"); rpcCode(err) != "runtime_away" {
		t.Errorf("new input = %v", err)
	}
	if _, err := send("other", "first"); rpcCode(err) != "runtime_away" {
		t.Errorf("other session = %v", err)
	}
}

func TestConcurrentDeliveriesShareTheFinalHandoverReceipt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		n, home := testNode(t)
		n.runtimes = newRuntimeRegistry()
		n.runtimeHost = &RuntimeHost{reg: n.runtimes}
		n.sourceSend.Store(true)
		release := make(chan struct{})
		offers, inputs := 0, 0
		source := switchRuntimeFixture(t, n, "files", func(method string, p map[string]any) (any, error) {
			if method != "session.send" {
				t.Errorf("unexpected offer %s", method)
			}
			offers++
			<-release
			return nil, handoverError()
		})
		n.runtimes.setSessions(source, []proto.Session{{SessionID: "handover", Cwd: home, Status: proto.StatusOffline}})
		switchRuntimeFixture(t, n, "active", func(method string, p map[string]any) (any, error) {
			if method == "session.items" {
				return map[string]any{"items": []proto.Item{}}, nil
			}
			if method != "session.send" || p["client_msg_id"] != "original" {
				t.Errorf("unexpected call %s %v", method, p)
			}
			inputs++
			return map[string]bool{"queued": true}, nil
		})
		params := json.RawMessage(`{"session_id":"handover","client_msg_id":"original","text":"Continue"}`)
		replies := make(chan bool, 2)
		for range 2 {
			go func() {
				res, err := n.handle(t.Context(), nodeproto.SourceSend, params)
				reply, _ := res.(map[string]any)
				if err != nil || reply["queued"] != true || reply["delivered"] != nil {
					t.Errorf("handover receipt = %v, %v", res, err)
				}
				replies <- true
			}()
			synctest.Wait()
		}
		close(release)
		<-replies
		<-replies
		if offers != 1 || inputs != 1 {
			t.Fatalf("offers = %d, inputs = %d", offers, inputs)
		}
	})
}
