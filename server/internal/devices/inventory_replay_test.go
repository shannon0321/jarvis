package devices

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestConfigureNodeFiltersLegacyInventoryBeforeHandoff(t *testing.T) {
	d, _, m, _ := dirsHub(t)
	f := connectDirsNode(t, m)
	ctx := context.Background()
	d.opts.Own = func(context.Context, string) map[string]json.RawMessage {
		return map[string]json.RawMessage{"codex_homes_blocked": json.RawMessage(`["~/bots/*"]`)}
	}
	reply := &devicewire.ConnectedReply{Configure: map[string]json.RawMessage{"codex": json.RawMessage(`{
 "homes":["/home/me/bots/one","/work"],
 "servers":[{"id":"hidden","home":"/home/me/bots/one","endpoint":"unix:///hidden"}],
 "usage_homes":["/home/me/bots/one"],"joined":{"aaaaaaaa":"one"}}`)}}
	m.configureNode(ctx, m.peer, d.withOwn(ctx, m.cfg.ID, reply), true)
	f.mu.Lock()
	defer f.mu.Unlock()
	raw := f.configure[0]["codex"]
	var got proto.CodexConfig
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Homes) != 1 || got.Homes[0] != "/work" || len(got.Servers) != 0 || got.UsageHomes == nil || len(*got.UsageHomes) != 0 || got.Joined["aaaaaaaa"] != "one" {
		t.Errorf("legacy node saw blocked inventory: %s", raw)
	}
}

// A node may report from inside node.configure, before its reply is read.
// A refused call releases nothing, and an accepted one releases the report once.
func TestInventoryRequiresConfiguredPeer(t *testing.T) {
	const joined = `{"joined":{"aaaaaaaa":"one"}}`
	for _, tc := range []struct {
		name, sent, report string
		forwarded          bool
	}{
		{"empty startup report", joined, `{}`, false},
		{"empty report over retained homes", `{"homes":["/work"]}`, `{}`, false},
		{"default home before merge", joined, `{"homes":["/default"]}`, false},
		{"synchronous merged report", joined, joined, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			replayInventoryCall(t, tc.sent, tc.report, tc.forwarded)
		})
	}
}

func replayInventoryCall(t *testing.T, sent, report string, forwarded bool) {
	d, _, m, _ := dirsHub(t)
	ctx := context.Background()
	m.dialNode = func(context.Context) (net.Conn, error) {
		client, server := net.Pipe()
		node := rpc.New("n", server)
		node.OnRequest = func(_ context.Context, method string, params json.RawMessage) (any, error) {
			if method != "node.configure" {
				return proto.NodeInfo{}, nil
			}
			var cfg struct {
				Codex json.RawMessage `json:"codex"`
			}
			if err := json.Unmarshal(params, &cfg); err != nil {
				return nil, err
			}
			if err := node.Notify("codex.inventory", json.RawMessage(report)); err != nil {
				return nil, err
			}
			if string(cfg.Codex) == "{}" {
				return nil, errors.New("refused")
			}
			return struct{}{}, nil
		}
		go func() { defer server.Close(); _ = node.Serve(ctx, server) }()
		return client, nil
	}
	m.cfg.Kind = "ssh"
	c, err := m.establish(ctx, cfgPath(m))
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	m.mu.Lock()
	m.peer, m.online = c.peer, true
	m.mu.Unlock()
	configure := func(raw string) {
		reply := &devicewire.ConnectedReply{Configure: map[string]json.RawMessage{"codex": json.RawMessage(raw)}}
		m.configureNode(ctx, c.peer, reply, true)
	}
	c.peer.OnEvent("codex.inventory", json.RawMessage(`{}`))
	configure("{}")
	c.peer.OnEvent("codex.inventory", json.RawMessage(`{}`))
	configure(sent)
	c.peer.OnEvent("codex.inventory", json.RawMessage(`{"homes":["/work"]}`))
	events := d.host().eventsOf(m.cfg.ID, "codex.inventory")
	if forwarded {
		if len(events) == 0 || string(events[0]) != report {
			t.Fatalf("missing synchronous report: %q", events)
		}
		events = events[1:]
	}
	if len(events) != 1 || string(events[0]) != `{"homes":["/work"]}` {
		t.Fatalf("inventories reaching hub=%q", events)
	}
}

// The manager must pass through fields introduced by newer peers, including
// fields on retained servers when a blocked server is filtered out.
func TestConfigureNodePreservesInventoryExtensions(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		filtered  bool
	}{
		{"unchanged", `{"homes":["/work"],"future":{"version":3}}`, false},
		{"filtered", `{"homes":["/blocked","/work"],"future":{"version":3},
 "servers":[{"id":"old","home":"/blocked","future":{"version":1}},
 {"id":"work","home":"/blocked","future":{"version":2}},
 {"id":"work","home":"/work","future":{"version":3}}]}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, m, _ := dirsHub(t)
			f := connectDirsNode(t, m)
			fields := map[string]json.RawMessage{"codex": json.RawMessage(tc.raw)}
			if tc.filtered {
				fields["codex_homes_blocked"] = json.RawMessage(`["/blocked"]`)
			}
			m.configureNode(context.Background(), m.peer, &devicewire.ConnectedReply{Configure: fields}, true)
			f.mu.Lock()
			defer f.mu.Unlock()
			raw := f.configure[0]["codex"]
			var got struct {
				Homes   []string
				Future  json.RawMessage
				Servers []struct {
					ID, Home string
					Future   json.RawMessage
				}
			}
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			if len(got.Homes) != 1 || got.Homes[0] != "/work" || string(got.Future) != `{"version":3}` {
				t.Errorf("forwarded inventory = %s", raw)
			}
			if tc.filtered && (len(got.Servers) != 1 || got.Servers[0].ID != "work" || got.Servers[0].Home != "/work" ||
				string(got.Servers[0].Future) != `{"version":3}`) {
				t.Errorf("forwarded servers = %s", raw)
			}
		})
	}
}
