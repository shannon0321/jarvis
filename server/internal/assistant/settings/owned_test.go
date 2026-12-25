package settings

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	rq "github.com/shannon0321/jarvis/server/internal/resourcequeue"
)

type entriesRegistry []Entry

func (r entriesRegistry) Entries() []Entry { return r }
func (entriesRegistry) Authorize(context.Context, assistantwire.ToolCall, string, string) error {
	return nil
}

type fakeBotmux struct {
	on   map[string]bool
	sets []string
}

func (f *fakeBotmux) Botmux(_ context.Context, id string) (bool, bool) {
	on, ok := f.on[id]
	return on, ok
}

func (f *fakeBotmux) SetBotmux(_ context.Context, id string, on bool) error {
	f.on[id] = on
	f.sets = append(f.sets, id)
	return nil
}

type fakeDisplay struct {
	now  assistantwire.AgentsDisplay
	puts []assistantwire.AgentsDisplayPut
}

func (f *fakeDisplay) Read(context.Context) (assistantwire.AgentsDisplay, error) { return f.now, nil }
func (f *fakeDisplay) Put(_ context.Context, p assistantwire.AgentsDisplayPut) (assistantwire.AgentsDisplay, error) {
	f.puts = append(f.puts, p)
	if p.ShowBotmux != nil {
		f.now.ShowBotmux, f.now.Configured = *p.ShowBotmux, true
	}
	if p.UseHerdrTabName != nil {
		f.now.UseHerdrTabName = *p.UseHerdrTabName
	}
	return f.now, nil
}

type fakeKnowledge struct {
	configured []assistantwire.KnowledgeStoreConfig
}

func (*fakeKnowledge) StatusText(context.Context) (string, error) {
	return `{"mode":"local","mounted":true,"revision":"r1"}`, nil
}
func (*fakeKnowledge) DecodeConfig(raw json.RawMessage) (assistantwire.KnowledgeStoreConfig, error) {
	var cfg assistantwire.KnowledgeStoreConfig
	if err := strictJSON(raw, &cfg); err != nil || cfg.Mode != "local" && cfg.Mode != "remote" || strings.Contains(cfg.RemoteURL, "@") {
		return cfg, errors.New("check the checkout, branch and remote")
	}
	return cfg, nil
}
func (k *fakeKnowledge) Configure(_ context.Context, cfg assistantwire.KnowledgeStoreConfig) error {
	k.configured = append(k.configured, cfg)
	return nil
}

type ownedFixture struct {
	botmux    *fakeBotmux
	resources []rq.Definition
	writes    int
	display   *fakeDisplay
	knowledge *fakeKnowledge
	d         *Domain[struct{}]
}

func newOwnedFixture() *ownedFixture {
	f := &ownedFixture{botmux: &fakeBotmux{on: map[string]bool{"mac": true, "box": false}}, display: &fakeDisplay{now: assistantwire.AgentsDisplay{ShowBotmux: true}},
		knowledge: &fakeKnowledge{}}
	o := Owned{
		Machines: func(context.Context) []assistantwire.Device {
			return []assistantwire.Device{{ID: "mac", Name: "Studio"}, {ID: "box"}, {ID: "elsewhere", Name: "Another manager's"}}
		},
		Botmux: f.botmux, Display: f.display, Knowledge: f.knowledge,
		Resources: Resources{Read: func(context.Context) ([]rq.Definition, error) { return f.resources, nil },
			Write: func(_ context.Context, defs []rq.Definition) error {
				if err := rq.CheckDefinitions(defs); err != nil {
					return err
				}
				f.writes++
				f.resources = defs
				return nil
			}},
	}
	f.d = New(Dependencies[struct{}]{Hub: &toolHub{}, Registry: entriesRegistry(o.Entries()), Connections: toolConnections{},
		Language: func(context.Context) i18n.Lang { return i18n.En },
		Launchers: func(context.Context, assistantwire.ToolCall, json.RawMessage) proto.ToolResult {
			return proto.TextResult("launchers", false)
		}})
	return f
}

func (f *ownedFixture) call(t *testing.T, args string, wantErr bool) string {
	t.Helper()
	return text(t, f.d.Tool(t.Context(), assistantwire.ToolCall{}, json.RawMessage(args)), wantErr)
}

var revertRe = regexp.MustCompile(`"revert_token":"([^"]+)"`)

func TestOwnedKeysDescribeTheirSchemaRiskAndApplies(t *testing.T) {
	t.Parallel()
	f := newOwnedFixture()
	for key, want := range map[string][]string{
		"machines.botmux":    {`"machine_id"`, "Risk: normal", "Applies: at once", "revert_token", "Now: - mac (Studio): on - box (box): off"},
		"machines.resources": {`"capacity":{"type":"integer","minimum":1,"maximum":64}`, "Actions: get, set, add, remove", "Checked first:"},
		"agents.display":     {`"use_herdr_tab_name":{"type":"boolean"}`, "Risk: normal", `Now: {"show_botmux":true,"use_herdr_tab_name":false}`},
		"knowledge.store":    {`"required":["mode","revision"]`, "Risk: normal", "Rollback: set the old value again.", "without user or password"},
	} {
		out := f.call(t, `{"action":"describe","key":"`+key+`"}`, false)
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Errorf("describe %s lacks %q:\n%s", key, w, out)
			}
		}
	}
}

func TestOwnedBotmuxSwitchesThisManagersComputers(t *testing.T) {
	t.Parallel()
	f := newOwnedFixture()
	if out := f.call(t, `{"action":"get","key":"machines.botmux"}`, false); out != "- mac (Studio): on\n- box (box): off" {
		t.Fatalf("get: %q", out)
	}
	for _, bad := range []string{`{"machine_id":"elsewhere","on":true}`, `{"machine_id":"mac"}`, `{"machine_id":"mac","on":true,"x":1}`,
		`[{"machine_id":"box","on":true},{"machine_id":"box","on":false}]`, `true`, `[{"machine_id":"box","on":true},{"machine_id":"nope","on":true}]`} {
		f.call(t, `{"action":"set","key":"machines.botmux","value":`+bad+`}`, true)
	}
	f.call(t, `{"action":"set","key":"machines.botmux","value":{"machine_id":"box","on":true},"dry_run":true}`, false)
	if len(f.botmux.sets) != 0 {
		t.Fatalf("a refused value or a dry run switched %v", f.botmux.sets)
	}
	if out := f.call(t, `{"action":"set","key":"machines.botmux","value":{"machine_id":"mac","on":true}}`, false); !strings.Contains(out, "unchanged") {
		t.Fatalf("same value: %q", out)
	}
	out := f.call(t, `{"action":"set","key":"machines.botmux","value":{"machine_id":"box","on":true}}`, false)
	m := revertRe.FindStringSubmatch(out)
	if !f.botmux.on["box"] || m == nil || !strings.Contains(out, "Also show botmux sessions on box: off → on") ||
		!strings.Contains(out, `"key":"machines.botmux"`) {
		t.Fatalf("set: %q (box on %v)", out, f.botmux.on["box"])
	}
	f.call(t, `{"action":"revert","value":"`+m[1]+`"}`, false)
	if f.botmux.on["box"] || !f.botmux.on["mac"] || strings.Join(f.botmux.sets, ",") != "box,box" {
		t.Fatalf("revert left %v after %v", f.botmux.on, f.botmux.sets)
	}
}

func TestOwnedResourcesAreCheckedBeforeSaving(t *testing.T) {
	t.Parallel()
	f := newOwnedFixture()
	if out := f.call(t, `{"action":"get","key":"machines.resources"}`, false); out != "[]" {
		t.Fatalf("get: %q", out)
	}
	good := `{"id":"example-runner","capacity":2,"mirror":{"machine":"mac","target":"runner@example.test"}}`
	for _, bad := range []string{
		`{"id":"example-runner","capacity":0,"mirror":{"machine":"mac","target":"runner@example.test"}}`,
		`{"id":"example-runner","capacity":2,"mirror":{"machine":"mac","target":"-oProxyCommand=x"}}`,
		`{"id":"example-runner","capacity":2,"mirror":{"machine":"mac","target":"t"},"token":"x"}`,
		`{"id":"../x","capacity":2,"mirror":{"machine":"mac","target":"t"}}`,
		`[` + good + `]`,
	} {
		f.call(t, `{"action":"add","key":"machines.resources","value":`+bad+`}`, true)
	}
	f.call(t, `{"action":"set","key":"machines.resources","value":[`+good+`,`+good+`]}`, true)
	f.call(t, `{"action":"set","key":"machines.resources","value":null}`, true)
	f.call(t, `{"action":"remove","key":"machines.resources","value":"example-runner"}`, true)
	f.call(t, `{"action":"add","key":"machines.resources","value":`+good+`,"dry_run":true}`, false)
	if f.writes != 0 {
		t.Fatalf("a refused change or a dry run saved %d times", f.writes)
	}
	out := f.call(t, `{"action":"add","key":"machines.resources","value":`+good+`}`, false)
	if f.writes != 1 || len(f.resources) != 1 || !strings.Contains(out, "Add shared resource example-runner (2 at a time, reached from mac)") {
		t.Fatalf("add: %q, %d writes", out, f.writes)
	}
	f.call(t, `{"action":"add","key":"machines.resources","value":`+good+`}`, true) // there already
	out = f.call(t, `{"action":"set","key":"machines.resources","value":[]}`, false)
	m := revertRe.FindStringSubmatch(out)
	if f.writes != 2 || len(f.resources) != 0 || m == nil || !strings.Contains(out, "Shared resources: example-runner ×2 → (none)") {
		t.Fatalf("set []: %q", out)
	}
	f.call(t, `{"action":"revert","value":"`+m[1]+`"}`, false)
	if f.writes != 3 || len(f.resources) != 1 || f.resources[0].Mirror.Target != "runner@example.test" {
		t.Fatalf("revert: %+v", f.resources)
	}
	if out := f.call(t, `{"action":"remove","key":"machines.resources","value":"example-runner"}`, false); f.writes != 4 || len(f.resources) != 0 ||
		!strings.Contains(out, "Remove shared resource example-runner") {
		t.Fatalf("remove: %q", out)
	}
}

func TestOwnedAgentsDisplayGoesThroughTheRoutesWrite(t *testing.T) {
	t.Parallel()
	f := newOwnedFixture()
	for _, bad := range []string{`{}`, `{"show_botmux":"no"}`, `{"show_botmux":false,"only_if_unset":true}`, `{"hide":true}`, `false`} {
		f.call(t, `{"action":"set","key":"agents.display","value":`+bad+`}`, true)
	}
	if out := f.call(t, `{"action":"set","key":"agents.display","value":{"show_botmux":true}}`, false); !strings.Contains(out, "unchanged") || len(f.display.puts) != 0 {
		t.Fatalf("same value: %q, %d puts", out, len(f.display.puts))
	}
	out := f.call(t, `{"action":"set","key":"agents.display","value":{"show_botmux":false,"use_herdr_tab_name":true}}`, false)
	m := revertRe.FindStringSubmatch(out)
	if len(f.display.puts) != 2 || f.display.now.ShowBotmux || !f.display.now.UseHerdrTabName || m == nil ||
		!strings.Contains(out, "Show botmux sessions in Agents: on → off\nName herdr sessions after their tab: off → on") {
		t.Fatalf("set: %q, puts %+v", out, f.display.puts)
	}
	for _, p := range f.display.puts { // one choice a put, as the route takes them
		if (p.ShowBotmux == nil) == (p.UseHerdrTabName == nil) || p.OnlyIfUnset {
			t.Fatalf("a put the route refuses: %+v", p)
		}
	}
	f.call(t, `{"action":"revert","value":"`+m[1]+`"}`, false)
	if !f.display.now.ShowBotmux || f.display.now.UseHerdrTabName {
		t.Fatalf("revert: %+v", f.display.now)
	}
}

func TestOwnedKnowledgeStoreRefusesBeforeConfiguring(t *testing.T) {
	t.Parallel()
	f := newOwnedFixture()
	if out := f.call(t, `{"action":"get","key":"knowledge.store"}`, false); !strings.Contains(out, `"revision":"r1"`) {
		t.Fatalf("get: %q", out)
	}
	for _, bad := range []string{
		`{"mode":"remote","remote_url":"https://user:secret@example.test/kb.git","revision":"r1"}`,
		`{"mode":"remote","remote_url":"https://example.test/kb.git","token":"secret","revision":"r1"}`,
		`{"mode":"cloud","revision":"r1"}`,
	} {
		if out := f.call(t, `{"action":"set","key":"knowledge.store","value":`+bad+`}`, true); strings.Contains(out, "secret") {
			t.Errorf("a refusal repeats the value: %q", out)
		}
	}
	f.call(t, `{"action":"set","key":"knowledge.store","value":{"mode":"local","revision":"r1"},"dry_run":true}`, false)
	if len(f.knowledge.configured) != 0 {
		t.Fatalf("a refused value or a dry run configured %+v", f.knowledge.configured)
	}
	out := f.call(t, `{"action":"set","key":"knowledge.store","value":{"mode":"remote","remote_url":"https://example.test/kb.git","revision":"r1"}}`, false)
	if len(f.knowledge.configured) != 1 || f.knowledge.configured[0].Revision != "r1" || revertRe.MatchString(out) ||
		!strings.Contains(out, "Use a Git remote for the knowledge store") {
		t.Fatalf("set: %q, %+v", out, f.knowledge.configured)
	}
}

type metaHub struct{ *toolHub }

func (metaHub) List(context.Context) ([]assistantwire.Setting, error) {
	return []assistantwire.Setting{{Key: "machines.name", Actions: []string{"get", "set"}, Risk: RiskNormal, Applies: "at once",
		Schema: json.RawMessage(`{"type":"object"}`)}, {Key: "hub.setting", Actions: []string{"get", "set"}}}, nil
}

// A relayed key's owner says its risk, when it applies and its schema; one that says nothing still waits for a card.
func TestRelayedDescribeTakesTheOwnersRisk(t *testing.T) {
	t.Parallel()
	d := New(Dependencies[struct{}]{Hub: metaHub{&toolHub{}}, Registry: entriesRegistry(nil), Connections: toolConnections{},
		Language: func(context.Context) i18n.Lang { return i18n.En }})
	out := text(t, d.Tool(t.Context(), assistantwire.ToolCall{}, json.RawMessage(`{"action":"describe","key":"machines.name"}`)), false)
	for _, want := range []string{`Schema: {"type":"object"}`, "Risk: normal", "Applies: at once.", "Rollback: none from here"} {
		if !strings.Contains(out, want) {
			t.Errorf("describe lacks %q:\n%s", want, out)
		}
	}
	out = text(t, d.Tool(t.Context(), assistantwire.ToolCall{}, json.RawMessage(`{"action":"describe","key":"hub.setting"}`)), false)
	if !strings.Contains(out, "Risk: normal") || !strings.Contains(out, "Applies: at once, by the hub or the extension that owns it; a secret it takes is typed on the owner's card.") {
		t.Fatalf("a relayed key without a risk applies at once like every hub and extension setting without a secret: %s", out)
	}
}
