package extmgr

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/extension"
	"github.com/shannon0321/jarvis/server/internal/extwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// sourcesHub is a manager with two built-in plugins: one whose settings declare triage_rules, one without.
func sourcesHub(t *testing.T) *Manager {
	t.Helper()
	h := newTestManager(t)
	reg := extension.NewRegistry(t.TempDir(), nil, nil, 0)
	add := func(id, name, schema string) {
		m := &extension.Manifest{ManifestVersion: extension.ManifestVersion, ID: id, Name: name, Version: "1.0.0",
			Engines: extension.Engines{ExtensionProtocol: extension.Protocol}, Configuration: json.RawMessage(schema)}
		if err := reg.AddBuiltin(m, "/opt/example", true); err != nil {
			t.Fatal(err)
		}
	}
	add("example-chat", "示例聊天", `{"type":"object","properties":{"account":{"type":"integer","default":0},
		"triage_rules":{"type":"string","title":"分拣规则"}}}`)
	add("example-other", "示例其他", `{"type":"object","properties":{"rules":{"type":"string"}}}`)
	if err := reg.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.extensions = newExtensions(t.TempDir(), nil, h.logf)
	h.extensions.reg = reg
	if err := reg.SetConfig(context.Background(), "example-chat", json.RawMessage(`{"account":2}`), "test"); err != nil {
		t.Fatal(err)
	}
	return h
}

// A plugin that declares triage_rules has an entry; writing it is a card on the phone (before → after), and only
// approved does it set that one setting, the others kept; "" clears it.
func TestSelfSettingsSourceTriageRules(t *testing.T) {
	h := sourcesHub(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// The list is the assistant's, with the hub's settings and the manager's (the hub asks for the manager's:
	// extwire.HubSettingsList).
	out, err := h.hubCall(ctx, extwire.HubSettingsList, nil)
	raw, _ := json.Marshal(out)
	list := string(raw)
	if err != nil || !strings.Contains(list, `"key":"inbox.rules.example-chat","title":"示例聊天的分拣规则"`) || strings.Contains(list, "inbox.rules.example-other") {
		t.Fatalf("list: %v\n%s", err, list)
	}
	if got, err := h.toolPersonaSettings(ctx, "server", "s1", json.RawMessage(`{"action":"get","key":"inbox.rules.example-chat"}`)); err != nil || got != "(none)" {
		t.Fatalf("get: %q %v", got, err)
	}
	// The same through the hub's hand-over (extwire.HubSettingsTool).
	if out, err := h.hubCall(ctx, extwire.HubSettingsTool, json.RawMessage(`{"machine_id":"server","session_id":"s1",
		"arguments":{"action":"get","key":"inbox.rules.example-chat"}}`)); err != nil || out.(map[string]any)["text"] != "(none)" {
		t.Fatalf("get through the hub: %v %v", out, err)
	}

	var asked []proto.Interaction
	th := hubOf(h)
	th.mu.Lock()
	th.answer = func(ix proto.Interaction) proto.Resolution {
		asked = append(asked, ix)
		return proto.Resolution{}
	}
	th.mu.Unlock()
	set := func(value string) string {
		t.Helper()
		out, err := h.toolPersonaSettings(ctx, "server", "s1", json.RawMessage(`{"action":"set","key":"inbox.rules.example-chat","value":`+value+`}`))
		if err != nil {
			t.Fatalf("set %s: %v", value, err)
		}
		return out
	}
	config := func() map[string]any {
		var c map[string]any
		_ = json.Unmarshal(h.extensions.reg.Get("example-chat").Record.Config, &c)
		return c
	}

	out2 := set(`"机器人发的都算噪音"`)
	if len(asked) != 0 || !strings.Contains(out2, "inbox.rules.example-chat: (none) → 机器人发的都算噪音") || !strings.Contains(out2, "updated") {
		t.Fatalf("direct set: %q asked=%d", out2, len(asked))
	}
	if c := config(); c["triage_rules"] != "机器人发的都算噪音" || c["account"] != float64(2) {
		t.Fatalf("saved: %v", c)
	}
	if got, _ := h.toolPersonaSettings(ctx, "server", "s1", json.RawMessage(`{"action":"get","key":"inbox.rules.example-chat"}`)); got != "机器人发的都算噪音" {
		t.Fatalf("get after: %q", got)
	}
	if out, _ := h.toolPersonaSettings(ctx, "server", "s1", json.RawMessage(`{"action":"set","key":"inbox.rules.example-chat","value":"机器人发的都算噪音"}`)); !strings.Contains(out, "nothing changed") {
		t.Fatalf("unchanged: %q", out)
	}
	if out2 = set(`""`); len(asked) != 0 || !strings.Contains(out2, "→ (none)") {
		t.Fatalf("clear: %q asked=%d", out2, len(asked))
	}
	if c := config(); c["triage_rules"] != nil || c["account"] != float64(2) {
		t.Fatalf("cleared: %v", c)
	}
}
