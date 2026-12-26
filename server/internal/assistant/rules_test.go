package assistant

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/sdk/go/wire"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// rulesHub is a fake hub with the machines and what the hub says for the assistant's directory.
func rulesHub(devices ...Device) *fakeHub {
	f := newFakeHub()
	f.devices = devices
	for _, d := range devices {
		f.sessions[d.ID] = nil
		f.hello.Assistant.Machines = append(f.hello.Assistant.Machines, d.ID)
	}
	if len(devices) > 0 {
		f.hello.Assistant.MachineID = devices[0].ID // the hub's own machine
	}
	return f
}

func (s *Service) standingRules(ctx context.Context, machine string, lark bool) string {
	return prompts.RenderAssistantRules(s.assistantPrompt(ctx, machine, lark, s.settings(ctx)))
}

// assistant.prepare carries the rules the node writes to AGENTS.md.
func TestGoldenAssistantRules(t *testing.T) {
	ctx := context.Background()
	f := rulesHub(Device{ID: "server", Name: "服务器", Kind: "local"}, Device{ID: "laptop", Name: "笔记本", Kind: "ssh", SSHHost: "laptop.example"},
		Device{ID: "desk", Name: "台式机", Kind: "ssh"})
	f.hello.Owner = "Example Owner"
	f.hello.OwnerNotes = "  I maintain the example service.\nSkills I use: demo-skill.  "
	s := newTestService(t, f)
	golden(t, "assistant_rules.full", s.standingRules(ctx, "server", false))

	bare := rulesHub(Device{ID: "server", Name: "服务器", Kind: "local"})
	s = newTestService(t, bare)
	golden(t, "assistant_rules.bare", s.standingRules(ctx, "server", false))
	// lark-cli.
	golden(t, "assistant_rules.lark_cli", s.standingRules(ctx, "server", true))

	// prepare writes it with what the hub says of lark-cli, for the machine it prepares.
	bare.larkCLI = true
	if _, err := s.prepare(ctx, "server"); err != nil {
		t.Fatal(err)
	}
	if got := bare.prepared[0]["rules_md"]; got != s.standingRules(ctx, "server", true) || bare.prepared[0]["dir"] != compat.StateDir+"/assistant" {
		t.Fatalf("assistant.prepare: %v", bare.prepared[0])
	}
	// A node from before rules_md reads only claude_md: the same text goes under that name too.
	if legacy := bare.prepared[0]["claude_md"]; legacy != bare.prepared[0]["rules_md"] {
		t.Fatalf("assistant.prepare: legacy claude_md %q, want the rules_md text", legacy)
	}
}

func TestGoldenAssistantViewRepair(t *testing.T) {
	golden(t, "assistant_view_repair", prompts.RenderAssistantViewRepair(prompts.AssistantViewRepair{Errors: []string{"persona-view block 0: fallback: include a plain text summary"}}))
}

func TestAssistantRichViewPromptExamplesAreValid(t *testing.T) {
	// The built-in persona-view skill carries the card manual.
	raw, err := os.ReadFile("../assistantskills/builtin/persona-view/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	blocks := wire.AssistantViewBlocks(text)
	if len(blocks) != 2 {
		t.Fatalf("prompt has %d examples, want 2", len(blocks))
	}
	for _, block := range blocks {
		if _, err := block.Parse(); err != nil {
			t.Fatalf("prompt teaches an invalid view: %v", err)
		}
	}
	for _, want := range []string{"submit=true", "native question tool", "fallback", "runs when it scrolls into view"} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing rich view guidance: %s", want)
		}
	}
	if strings.Contains(text, "助手的卡片点不了") {
		t.Fatal("interactive guidance still teaches read-only cards")
	}
}

func TestGoldenMainHandoff(t *testing.T) {
	golden(t, "main_handoff", prompts.RenderMainHandoff(prompts.MainHandoff{FromID: "a1b2c3d4-0000-4000-8000-000000000001",
		Until: "11月4日 21:30", Summary: "示例摘要：用户在整理周末出游计划，酒店已订好，还差火车票。",
		Recent: []prompts.HandoffTurn{{Role: "user", Text: "示例问题：火车票买了吗"}, {Role: "assistant", Text: "示例回答：还没有，等你确认时间"}},
		Text:   "今天有什么安排"}))
	golden(t, "main_handoff.recent_only", prompts.RenderMainHandoff(prompts.MainHandoff{FromID: "a1b2c3d4-0000-4000-8000-000000000001",
		Until: "11月4日 21:30", Recent: []prompts.HandoffTurn{{Role: "user", Text: "示例问题"}}, Text: "接着说"}))
	golden(t, "main_handoff.empty", prompts.RenderMainHandoff(prompts.MainHandoff{FromID: "a1b2c3d4-0000-4000-8000-000000000001",
		Until: "11月4日 21:30", Text: "你好"}))
}

// The AGENTS.md is English for every locale and names the user's language (AGENTS/protocol/i18n.md); zh-Hans, or a hub that
// says none, reads "Simplified Chinese", and only that name differs between locales.
func TestGoldenAssistantRulesLanguage(t *testing.T) {
	ctx := context.Background()
	f := rulesHub(Device{ID: "server", Name: "服务器", Kind: "local"})
	s := newTestService(t, f)
	before := s.standingRules(ctx, "server", false)
	if !strings.Contains(before, "Reply in Simplified Chinese ") {
		t.Fatal("the default AGENTS.md lost its answer language")
	}
	f.hello.Locale = "zh-Hans"
	if got := s.standingRules(ctx, "server", false); got != before {
		t.Fatal("zh-Hans changed the AGENTS.md")
	}
	for locale, name := range map[string]string{"en": "English"} {
		f.hello.Locale = locale
		got := s.standingRules(ctx, "server", false)
		if !strings.Contains(got, "Reply in "+name+" ") || strings.Contains(got, "Simplified Chinese") {
			t.Fatalf("%s: no %q", locale, name)
		}
		if want := strings.ReplaceAll(before, "Simplified Chinese", name); got != want {
			t.Fatalf("%s: the AGENTS.md differs by more than the language name", locale)
		}
		// The header names the response language.
		header, _, _ := strings.Cut(got, "\n## ")
		golden(t, "assistant_relay_instructions."+locale, strings.TrimSpace(header))
	}
}

func TestPrepareSharesStandingRulesAcrossLaunchers(t *testing.T) {
	ctx := t.Context()
	f := rulesHub(Device{ID: "server", Name: "Server", Kind: "local"}, Device{ID: "desk", Name: "Desk", Kind: "link"})
	s := newTestService(t, f)
	if _, err := s.prepare(ctx, "server"); err != nil {
		t.Fatal(err)
	}
	payload := f.prepared[len(f.prepared)-1]
	rules := s.standingRules(ctx, "server", false)
	if payload["rules_md"] != rules || strings.Contains(rules, "## Connected computers") {
		t.Fatalf("shared standing rules: %v", payload)
	}
	if _, ok := payload["work_guide_md"].(string); !ok {
		t.Fatal("prepare did not send the default work guide variant")
	}
	for _, field := range []string{"agents_md", "agents_work_guide_md", "agents_md_split"} {
		if _, ok := payload[field]; ok {
			t.Errorf("unexpected prepare field %s", field)
		}
	}

	setSettings(t, s, func(v *Settings) { v.Launcher = "agy" })
	if _, wrote, err := s.prepareSpaceIf(ctx, "server", "", true, true); err != nil || wrote {
		t.Fatalf("launcher change wrote=%v: %v", wrote, err)
	}
}

func TestDeviceTopologyChangesDoNotRewriteAgentsMD(t *testing.T) {
	ctx := t.Context()
	f := rulesHub(
		Device{ID: "server", Name: "Server", Kind: "local", Online: true, Home: "/home/me"},
		Device{ID: "laptop", Name: "Laptop", Kind: "link", Online: true},
	)
	s := newTestService(t, f)
	setSettings(t, s, func(v *Settings) { v.MachineID = "server" })

	s.refreshInstructions(ctx)
	if len(f.prepared) != 1 {
		t.Fatalf("initial prepare count = %d, want 1", len(f.prepared))
	}
	initial, _ := f.prepared[0]["rules_md"].(string)
	if strings.Contains(initial, "## Connected computers") {
		t.Fatalf("standing AGENTS.md still embeds Connected computers:\n%s", initial)
	}

	// Machine goes offline, is removed, a new machine connects, and names change.
	f.devices = []Device{
		{ID: "server", Name: "Renamed Server", Kind: "local", Online: true, Home: "/home/me"},
		{ID: "mini", Name: "Mac mini", Kind: "link", Online: true},
	}
	s.refreshInstructions(ctx)
	if len(f.prepared) != 1 {
		t.Fatalf("device topology change triggered %d extra prepare(s)", len(f.prepared)-1)
	}
	if got := s.standingRules(ctx, "server", false); got != initial {
		t.Fatalf("standing AGENTS.md changed after device update:\nwant:\n%s\ngot:\n%s", initial, got)
	}
}
