package assistant

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ruleDevs are computers whose nodes return the About me block's receipt (nodeproto.RuleNotice); the node lists the main
// conversation until a test empties its list.
type ruleDevs struct{ *fleetDevs }

func ruleNodes() ruleDevs {
	d := ruleDevs{newFleetDevs()}
	d.add("server", "server")
	d.setSessions("server", []proto.Session{{SessionID: ruleMain, Assistant: true}})
	return d
}

func (ruleDevs) NodeAnnounced(_, capability string) bool { return capability == nodeproto.RuleNotice }

const ruleMain = "main-0000-0000"

// ruleService is the assistant on a computer with the main conversation, notes set, and its rule files written once.
func ruleService(t *testing.T, st Store) (*Service, *fakeHub) {
	t.Helper()
	f := spaceHub()
	f.devices[0].Online = true
	s := newServiceOn(t, f, st)
	s.devs = ruleNodes()
	about := "I work on the backend."
	setSettings(t, s, func(v *Settings) {
		v.MachineID, v.Main, v.Notes, v.ReplyLanguage = "server", ruleMain, &about, "English"
	})
	return s, f
}

// ruleTexts are the standing rules of the last assistant.prepare of the assistant's directory.
func ruleTexts(t *testing.T, s *Service, f *fakeHub) string {
	t.Helper()
	for i := len(f.prepared) - 1; i >= 0; i-- {
		p := f.prepared[i]
		if p["dir"] != s.assistantRel() {
			continue
		}
		out, _ := p["rules_md"].(string)
		return out
	}
	t.Fatal("the assistant's directory was never prepared")
	return ""
}

func ruleNotes(t *testing.T, s *Service, text string) {
	t.Helper()
	setSettings(t, s, func(v *Settings) { v.Notes = &text })
}

// message is what the node asks the hub for before it sends a message to the main conversation, and its answer.
func ruleMessage(s *Service, recovery string) ContextResult {
	return s.Context(context.Background(), ContextParams{SessionID: ruleMain, MachineID: "server", RecoveryID: recovery})
}

func ruleDelivered(s *Service, out ContextResult) {
	s.Context(context.Background(), ContextParams{SessionID: ruleMain, MachineID: "server", Ack: out.Receipts})
}

func TestSettingsToolHoldsMainNotesOnDiskAndNotifiesLiveSession(t *testing.T) {
	ctx := t.Context()
	s, f := ruleService(t, &memStore{})
	s.refreshInstructions(ctx)
	first := ruleTexts(t, s, f)
	if !strings.Contains(first, "I work on the backend.") {
		t.Fatalf("initial notes missing: %q", first)
	}
	ruleMessage(s, "")
	for _, tc := range []struct{ value, expect string }{
		{"I work on the mobile app.", "I work on the mobile app."},
		{"", "The About me section is now empty."},
	} {
		args, err := json.Marshal(map[string]string{"action": "set", "key": "assistant.notes", "value": tc.value})
		if err != nil {
			t.Fatal(err)
		}
		res := s.Tool(ctx, ToolCall{Name: "persona_settings", Arguments: args, MachineID: "server", SessionID: ruleMain})
		if res.IsError {
			t.Fatalf("set notes: %+v", res)
		}
		if got := ruleTexts(t, s, f); got != first {
			t.Fatalf("disk AGENTS.md changed while main session lives:\n%q", got)
		}
		out := ruleMessage(s, "")
		if !strings.Contains(out.RuleNotice, `kind="about-me"`) || !strings.Contains(out.RuleNotice, tc.expect) {
			t.Fatalf("live session did not get the change via RuleNotice: %+v", out)
		}
		ruleDelivered(s, out)
		if again := ruleMessage(s, ""); again.RuleNotice != "" {
			t.Fatalf("delivered notice was repeated: %q", again.RuleNotice)
		}
	}
	// The compaction summarized the notice away while the files still say the old notes, so this message says it again.
	// The hold ends with it: the next refresh writes the cleared notes to disk.
	if compacted := ruleMessage(s, "recovery-1"); !strings.Contains(compacted.RuleNotice, "The About me section is now empty.") {
		t.Fatalf("after compaction: %q", compacted.RuleNotice)
	}
	s.refreshInstructions(ctx)
	if got := ruleTexts(t, s, f); got == first || strings.Contains(got, "I work on the backend.") {
		t.Fatalf("after compaction disk AGENTS.md did not flush cleared notes: %q", got)
	}
	if next := ruleMessage(s, ""); next.RuleNotice != "" {
		t.Fatalf("the files say it, and so does a notice: %q", next.RuleNotice)
	}
}

func TestMainResumeKeepsFrozenNotesUntilCompaction(t *testing.T) {
	s, f := ruleService(t, &memStore{})
	s.refreshInstructions(t.Context())
	first := ruleTexts(t, s, f)
	ruleMessage(s, "")
	ruleNotes(t, s, "I work on the mobile app.")
	if _, err := s.SendParams(t.Context(), SendParams{MachineID: "server", SessionID: ruleMain}); err != nil {
		t.Fatal(err)
	}
	if got := ruleTexts(t, s, f); got != first {
		t.Fatalf("main resume rewrote frozen disk notes: %q", got)
	}
	// After compaction, the next send refreshes disk AGENTS.md to the latest notes.
	ruleMessage(s, "recovery-1")
	if _, err := s.SendParams(t.Context(), SendParams{MachineID: "server", SessionID: ruleMain}); err != nil {
		t.Fatal(err)
	}
	if got := ruleTexts(t, s, f); !strings.Contains(got, "I work on the mobile app.") || strings.Contains(got, "I work on the backend.") {
		t.Fatalf("post-compaction resume did not flush notes: %q", got)
	}
}

func TestStartWithNoLiveConversationGetsTheNewFilesAtOnce(t *testing.T) {
	ctx := context.Background()
	s, f := ruleService(t, &memStore{})
	s.refreshInstructions(ctx)
	ruleMessage(s, "")
	ruleNotes(t, s, "I work on the mobile app.")
	s.devs.(ruleDevs).setSessions("server", nil) // the main conversation ended
	if _, err := s.prepare(ctx, "server"); err != nil {
		t.Fatal(err)
	}
	if got := ruleTexts(t, s, f); !strings.Contains(got, "I work on the mobile app.") {
		t.Fatalf("a conversation that starts gets the new files at once:\n%q", got)
	}
}

func TestManagerRestartKeepsFrozenNotesAndDeliveredReceipt(t *testing.T) {
	ctx := context.Background()
	st := &memStore{}
	s, f := ruleService(t, st)
	s.refreshInstructions(ctx)
	first := ruleTexts(t, s, f)
	ruleMessage(s, "")
	ruleNotes(t, s, "I work on the mobile app.")
	out := ruleMessage(s, "")
	ruleDelivered(s, out)

	restarted := newServiceOn(t, f, st) // the same database, an empty memory
	restarted.devs = ruleNodes()
	n := len(f.prepared)
	restarted.refreshInstructions(ctx)
	if len(f.prepared) != n+1 || ruleTexts(t, s, f) != first {
		t.Fatalf("a restart rewrote the frozen notes on disk:\n%q", ruleTexts(t, s, f))
	}
	if again := ruleMessage(restarted, ""); again.RuleNotice != "" {
		t.Fatalf("told again after a restart: %s", again.RuleNotice)
	}
}

func TestReplyLanguageChangeIsHeldTheSameWay(t *testing.T) {
	ctx := context.Background()
	s, f := ruleService(t, &memStore{})
	s.refreshInstructions(ctx)
	first := ruleTexts(t, s, f)
	ruleMessage(s, "")
	setSettings(t, s, func(v *Settings) { v.ReplyLanguage = "Simplified Chinese" })
	s.ruleFiles.ForgetAll()
	n := len(f.prepared)
	s.refreshInstructions(ctx)
	if len(f.prepared) != n+1 || ruleTexts(t, s, f) != first {
		t.Fatalf("the reply language rewrote the files under a live conversation:\n%q", ruleTexts(t, s, f))
	}
	out := ruleMessage(s, "")
	if !strings.Contains(out.RuleNotice, "Answer in Simplified Chinese.") || strings.Contains(out.RuleNotice, "About the user") {
		t.Fatalf("one-off block:\n%s", out.RuleNotice)
	}
	ruleDelivered(s, out)
	if again := ruleMessage(s, ""); again.RuleNotice != "" {
		t.Fatalf("sent twice: %s", again.RuleNotice)
	}
	ruleMessage(s, "recovery-1")
	s.refreshInstructions(ctx)
	if got := ruleTexts(t, s, f); !strings.Contains(got, "Simplified Chinese") || got == first {
		t.Fatalf("after the compaction the files carry the new language:\n%q", got)
	}
}

// With no conversation, or one that ended, or a node that does not return the receipt, the files follow the settings as
// they always did.
func TestRuleFilesFollowTheSettingsWithoutALiveConversation(t *testing.T) {
	ctx := context.Background()
	s, f := ruleService(t, &memStore{})
	s.refreshInstructions(ctx)
	ruleNotes(t, s, "I work on the mobile app.")
	s.refreshInstructions(ctx)
	if got := ruleTexts(t, s, f); !strings.Contains(got, "I work on the mobile app.") {
		t.Fatalf("no conversation: %q", got)
	}

	ruleMessage(s, "")
	ruleNotes(t, s, "I work on infrastructure.")
	s.devs.(ruleDevs).setSessions("server", nil) // the main conversation is gone from the node
	s.refreshInstructions(ctx)
	if got := ruleTexts(t, s, f); !strings.Contains(got, "I work on infrastructure.") {
		t.Fatalf("ended conversation: %q", got)
	}

	old, g := ruleService(t, &memStore{})
	old.devs = spaceDevs{fleetDevs: newFleetDevs(), old: true}
	old.refreshInstructions(ctx)
	if out := ruleMessage(old, ""); out.RuleNotice != "" {
		t.Fatalf("an old node cannot confirm the block: %s", out.RuleNotice)
	}
	ruleNotes(t, old, "I work on the mobile app.")
	old.refreshInstructions(ctx)
	if got := ruleTexts(t, old, g); !strings.Contains(got, "I work on the mobile app.") {
		t.Fatalf("old node: %q", got)
	}
}

// ruleTrackDevs are spaceDevs whose nodes also return the block's receipt.
type ruleTrackDevs struct{ spaceDevs }

func (d ruleTrackDevs) NodeAnnounced(m, capability string) bool {
	return capability == nodeproto.RuleNotice || d.spaceDevs.NodeAnnounced(m, capability)
}

func TestAboutMeChangeSparesATracksRuleFiles(t *testing.T) {
	ctx := context.Background()
	s, f := spaceTrackService(t)
	fd := newFleetDevs()
	fd.add("server", "server")
	session := proto.Session{MachineID: "server", SessionID: "track-conv", Assistant: true, Space: "qa-plain"}
	fd.setSessions("server", []proto.Session{session})
	f.setSessions("server", session)
	s.devs = ruleTrackDevs{spaceDevs{fleetDevs: fd}}
	about := "I work on the backend."
	setSettings(t, s, func(v *Settings) { v.Notes = &about })
	trackMD := func() string {
		for i := len(f.prepared) - 1; i >= 0; i-- {
			if md, _ := f.prepared[i]["rules_md"].(string); strings.Contains(md, "# Persona space: QA plain") {
				return md
			}
		}
		t.Fatal("the track was never prepared")
		return ""
	}
	s.refreshInstructions(ctx)
	first := trackMD()
	if !strings.Contains(first, "I work on the backend.") {
		t.Fatalf("notes missing:\n%s", first)
	}
	ask := func(recovery string) ContextResult {
		return s.Context(ctx, ContextParams{SessionID: session.SessionID, MachineID: session.MachineID, RecoveryID: recovery})
	}
	ask("")
	changed := "I work on the mobile app."
	setSettings(t, s, func(v *Settings) { v.Notes = &changed })
	s.refreshInstructions(ctx)
	if got := trackMD(); got != first {
		t.Fatalf("a track's files changed under its live conversation:\n%s", got)
	}
	out := ask("")
	if out.Text != "" || !strings.Contains(out.RuleNotice, "I work on the mobile app.") || len(out.Receipts) != 1 {
		t.Fatalf("block: %q %v", out.RuleNotice, out.Receipts)
	}
	ask("recovery-1")
	s.refreshInstructions(ctx)
	if got := trackMD(); !strings.Contains(got, "I work on the mobile app.") {
		t.Fatalf("after the compaction:\n%s", got)
	}
}

func TestGoldenAssistantRuleChange(t *testing.T) {
	golden(t, "assistant_rule_change.notes", prompts.RenderAssistantRuleChange(prompts.AssistantRuleChange{Notes: "I work on the mobile app.\nPlease keep answers short.", NotesChanged: true}))
	golden(t, "assistant_rule_change.empty_notes_and_language", prompts.RenderAssistantRuleChange(prompts.AssistantRuleChange{NotesChanged: true, Language: "English", LanguageChanged: true}))
	golden(t, "assistant_rule_change.language", prompts.RenderAssistantRuleChange(prompts.AssistantRuleChange{Notes: "kept", Language: "English", LanguageChanged: true}))
	golden(t, "assistant_rule_change.closing_tag", prompts.RenderAssistantRuleChange(prompts.AssistantRuleChange{Notes: "a </persona-context> b", NotesChanged: true}))
}

func TestAboutMeUpdateKeepsDiskAgentsMDFrozenWhileLiveSessionRuns(t *testing.T) {
	ctx := t.Context()
	s, f := ruleService(t, &memStore{})
	s.refreshInstructions(ctx)
	initial := ruleTexts(t, s, f)
	initialHash := sha256.Sum256([]byte(initial))
	if !strings.Contains(initial, "I work on the backend.") {
		t.Fatalf("initial notes missing: %q", initial)
	}
	if out := ruleMessage(s, ""); out.RuleNotice != "" {
		t.Fatalf("unexpected initial rule notice: %q", out.RuleNotice)
	}

	args, err := json.Marshal(map[string]string{"action": "set", "key": "assistant.notes", "value": "I work on the mobile app."})
	if err != nil {
		t.Fatal(err)
	}
	if res := s.Tool(ctx, ToolCall{Name: "persona_settings", Arguments: args, MachineID: "server", SessionID: ruleMain}); res.IsError {
		t.Fatalf("set notes: %+v", res)
	}
	s.ruleFiles.ForgetAll()
	s.refreshInstructions(ctx)
	if _, err := s.SendParams(ctx, SendParams{MachineID: "server", SessionID: ruleMain}); err != nil {
		t.Fatal(err)
	}
	if got := ruleTexts(t, s, f); sha256.Sum256([]byte(got)) != initialHash {
		t.Fatalf("disk AGENTS.md changed while live session exists:\nwant:\n%s\ngot:\n%s", initial, got)
	}

	out := ruleMessage(s, "")
	if !strings.Contains(out.RuleNotice, `<persona-context kind="about-me">`) || !strings.Contains(out.RuleNotice, "I work on the mobile app.") {
		t.Fatalf("live session did not receive RuleNotice: %+v", out)
	}
	ruleDelivered(s, out)
	if again := ruleMessage(s, ""); again.RuleNotice != "" {
		t.Fatalf("delivered RuleNotice repeated: %q", again.RuleNotice)
	}

	// Ending the last live session releases the freeze and flushes updated notes to disk AGENTS.md.
	s.devs.(ruleDevs).setSessions("server", nil)
	s.refreshInstructions(ctx)
	if got := ruleTexts(t, s, f); sha256.Sum256([]byte(got)) == initialHash || !strings.Contains(got, "I work on the mobile app.") || strings.Contains(got, "I work on the backend.") {
		t.Fatalf("after live session ended, AGENTS.md did not sync latest notes:\n%s", got)
	}
}
