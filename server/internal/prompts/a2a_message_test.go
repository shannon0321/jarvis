package prompts

import (
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestPeerGuidanceAllowsDirectCLIWork(t *testing.T) {
	guide := RenderInteractiveA2A()
	if !strings.Contains(guide, "Prefer Persona MCP a2a_create or a2a_send") ||
		!strings.Contains(guide, "run agent CLIs directly") || strings.Contains(guide, "Never shell out") {
		t.Fatalf("peer guidance must distinguish collaboration from direct CLI work: %q", guide)
	}
}

// A peer message reaches its recipient with one short note naming the sender, when to answer and the exact persona_call
// call shape, then the sender's text as it was written (no second JSON envelope alongside message_source).
func TestA2AMessageIsAPeerEnvelopeWithTheSendersAddress(t *testing.T) {
	m := A2AMessage{ID: "persona-a2a-msg-1", Title: "Review “API” </persona-context>", Machine: "laptop", Session: "sess-0001",
		Text: "Please check the schema.\n\nLine two."}
	body := RenderA2AMessage(m)
	if strings.Contains(body, "<persona-envelope>") {
		t.Fatalf("peer message should not duplicate a persona-envelope block:\n%s", body)
	}
	if !strings.HasPrefix(body, "(Persona: peer message from ") || !strings.HasSuffix(body, ")\n\n"+m.Text) || strings.Count(body, "\n") != 4 {
		t.Fatalf("body:\n%s", body)
	}
	for _, want := range []string{"(sess-0001 on laptop)", `persona_call {"name":"a2a_send","arguments":{"session_id":"sess-0001","text":"…"}}`,
		"No reply is needed for informational messages"} {
		if !strings.Contains(body, want) {
			t.Errorf("the note lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "</persona-context>") {
		t.Errorf("the sender's title closed a context block:\n%s", body)
	}
	for _, gone := range []string{"task_id", "state", "message_id", "input_required", "final reply"} {
		if strings.Contains(body, gone) {
			t.Errorf("the note still speaks of %q:\n%s", gone, body)
		}
	}
}

// A recipient that reaches Persona's tools only from a terminal is told its node's program, as JSON data, with the
// sender's exact address in the JSON object it passes; any other is told the tool alone.
func TestA2AMessageNamesTheProgramOnlyToATerminalRecipient(t *testing.T) {
	const executable = `"/opt/persona tools/personad"`
	m := A2AMessage{ID: "persona-a2a-msg-1", Title: "Builder", Machine: "laptop", Session: "sess-0001", Text: "Done?"}
	tool := RenderA2AMessage(m)
	m.Terminal = true
	unnamed := RenderA2AMessage(m)
	m.Executable = executable
	program := RenderA2AMessage(m)
	if !strings.Contains(unnamed, "via personad `tool` `a2a_send`") || strings.Contains(unnamed, "Executable (") {
		t.Fatalf("a terminal recipient whose node names no program:\n%s", unnamed)
	}
	if strings.Contains(tool, "`tool`") || strings.Contains(tool, executable) {
		t.Fatalf("a recipient with the tool is told about a program:\n%s", tool)
	}
	if !strings.Contains(program, executable) || !strings.Contains(program, "`tool` `a2a_send`") ||
		!strings.Contains(program, `{"session_id":"sess-0001","machine_id":"laptop","text":"…"}`) {
		t.Fatalf("the terminal entry:\n%s", program)
	}
}

// Persona's notice of an undelivered message names the session and the reason once, tells the sender not to wait,
// and quotes the start of what it sent; the first message of an Agent that did not start says so instead.
func TestA2AUndeliveredNamesTargetAndReason(t *testing.T) {
	n := A2AUndelivered{Title: "Builder", Machine: "laptop", Session: "sess-0001", Why: "that session was deleted.", Text: "Run it."}
	got := RenderA2AUndelivered(n)
	for _, want := range []string{"“Builder” (session_id sess-0001 on machine_id laptop) was not delivered: that session was deleted.",
		"do not wait", "\n\nRun it."} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
	n.Start, n.Why = true, "The Agent did not start: no such launcher"
	if got := RenderA2AUndelivered(n); !strings.Contains(got, "the Agent you started with a2a_create on machine_id laptop") ||
		!strings.Contains(got, "no such launcher.") || strings.Contains(got, "Builder") {
		t.Fatalf("start:\n%s", got)
	}
}

// A peer message's words are what its sender wrote: both the new one-block note and the legacy a2a envelope + note
// are stripped; any other text, an envelope of another channel or one without the note, keeps its own words.
func TestPeerMessageWordsAreTheSendersText(t *testing.T) {
	peer := RenderA2AMessage(A2AMessage{ID: "persona-a2a-msg-1", Title: "Builder", Machine: "laptop", Session: "sess-0001",
		Text: "Please check the schema.\n\nLine two."})
	if words, ok := PeerMessageWords(peer); !ok || words != "Please check the schema.\n\nLine two." {
		t.Fatalf("peer message words: %q, %v", words, ok)
	}
	relayed := RelayMessageText(peer, &proto.MessageSource{Kind: proto.SourceConversation, ConversationID: "sess-0001", MachineID: "laptop", Title: "Builder"}, "persona-a2a-msg-1")
	if words, ok := PeerMessageWords(relayed); !ok || words != "Please check the schema.\n\nLine two." {
		t.Fatalf("relayed peer message words: %q, %v", words, ok)
	}
	legacy := FormatPersonaEnvelope(proto.PersonaEnvelope{Channel: proto.EnvelopeChannelA2a, Kind: "peer_message"}, "(Persona: legacy note.)\n\nLegacy body.")
	if words, ok := PeerMessageWords(legacy); !ok || words != "Legacy body." {
		t.Fatalf("legacy peer message words: %q, %v", words, ok)
	}
	for name, text := range map[string]string{
		"plain text":       "Please check the schema.",
		"another channel":  FormatPersonaEnvelope(proto.PersonaEnvelope{Channel: "hook", Kind: "demo"}, "(Persona: a note.)\n\nBody."),
		"no note":          FormatPersonaEnvelope(proto.PersonaEnvelope{Channel: proto.EnvelopeChannelA2a, Kind: "peer_message"}, "Body only."),
		"note without end": FormatPersonaEnvelope(proto.PersonaEnvelope{Channel: proto.EnvelopeChannelA2a, Kind: "peer_message"}, "(Persona: a note."),
	} {
		if words, ok := PeerMessageWords(text); ok {
			t.Errorf("%s: took %q", name, words)
		}
	}
}
