package codex

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestCodexAndRelayModelsAdvertiseNativeEffortsAndGatewayDefaults(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()

	r := NewRuntime(Config{
		Dialect: "codex",
		Clock:   clockFixture{},
		Profiles: []Profile{
			{Name: "codex"},
			{
				Name: "codex-relay", DisplayName: "Codex Relay",
				Model: "relay-gpt-6-2-sol",
				Models: []proto.ProviderModel{
					{ID: "relay-gpt-6-2-sol", Name: "Relay GPT-6.2 Sol"},
					{ID: "relay-gpt-6.1-sol", Name: "Relay 6.1 Sol"},
				},
			},
		},
		Spawner: spawnFixture(func(_ context.Context, spec Launch) (io.ReadWriteCloser, error) {
			runtimeConn, app := newAppFixture(t)
			go func() {
				app.answer(app.receive("initialize"), map[string]any{})
				app.receive("initialized")
				req := app.receive("model/list")
				if spec.Profile == "codex-relay" {
					app.write(map[string]any{"id": req.ID, "error": map[string]any{"code": -32600, "message": "catalog unavailable"}})
					return
				}
				app.answer(req, map[string]any{
					"data": []map[string]any{
						{
							"id":                     "gpt-6.2-sol",
							"model":                  "gpt-6.2-sol",
							"displayName":            "6.2 Sol",
							"isDefault":              true,
							"defaultReasoningEffort": "low",
							"supportedReasoningEfforts": []map[string]any{
								{"reasoningEffort": "low"}, {"reasoningEffort": "medium"}, {"reasoningEffort": "high"},
								{"reasoningEffort": "xhigh"}, {"reasoningEffort": "max"}, {"reasoningEffort": "ultra"},
							},
						},
						{
							"id":                        "gateway/plain-embed",
							"model":                     "gateway/plain-embed",
							"defaultReasoningEffort":    "none",
							"supportedReasoningEfforts": []map[string]any{},
						},
					},
				})
			}()
			return runtimeConn, nil
		}),
	})

	runtimeSide, nodeSide := net.Pipe()
	defer runtimeSide.Close()
	defer nodeSide.Close()
	helloCh := make(chan json.RawMessage, 1)
	node := rpc.New("node", nodeSide)
	node.OnRequest = func(_ context.Context, method string, raw json.RawMessage) (any, error) {
		if method == "runtime.hello" {
			helloCh <- raw
		}
		return map[string]bool{"ok": true}, nil
	}
	go func() { _ = node.Serve(ctx, nodeSide) }()
	go func() { _ = r.Serve(ctx, runtimeSide) }()

	var hello struct {
		Launchers []struct {
			Name        string `json:"name"`
			DisplayName string `json:"display_name"`
		} `json:"launchers"`
	}
	select {
	case raw := <-helloCh:
		if err := json.Unmarshal(raw, &hello); err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for runtime.hello")
	}
	if len(hello.Launchers) != 2 || hello.Launchers[0].DisplayName != "Codex" || hello.Launchers[1].DisplayName != "Codex Relay" {
		t.Fatalf("hello launchers = %+v", hello.Launchers)
	}

	var codexCatalog proto.LauncherModels
	callFixture(t, ctx, node, "launchers.models", map[string]string{"launcher": "codex"}, &codexCatalog)
	if !codexCatalog.SupportsStartEffort || len(codexCatalog.Models) != 2 {
		t.Fatalf("codex catalog = %+v", codexCatalog)
	}
	if m := codexCatalog.Models[0]; !slices.Equal(m.Efforts, []string{"low", "medium", "high", "xhigh", "max", "ultra"}) || m.DefaultEffort != "low" {
		t.Fatalf("Codex reasoning model = %+v", m)
	}
	if m := codexCatalog.Models[1]; len(m.Efforts) != 0 || m.DefaultEffort != "" {
		t.Fatalf("Codex model without reasoning = %+v", m)
	}

	var relayCatalog proto.LauncherModels
	callFixture(t, ctx, node, "launchers.models", map[string]string{"launcher": "codex-relay"}, &relayCatalog)
	if !relayCatalog.SupportsStartEffort || len(relayCatalog.Models) != 2 {
		t.Fatalf("codex-relay catalog = %+v", relayCatalog)
	}
	for _, m := range relayCatalog.Models {
		if !slices.Equal(m.Efforts, []string{"low", "medium", "high", "xhigh"}) || m.DefaultEffort != "xhigh" {
			t.Fatalf("relay model %s efforts = %v", m.ID, m.Efforts)
		}
	}
}
