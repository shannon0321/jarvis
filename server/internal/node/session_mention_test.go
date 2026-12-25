package node

import (
	"cmp"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	quotedSession = "0d000000-0000-4000-8000-00000000000b"
	// exampleProgram is a node's program in the goldens: a placeholder path.
	exampleProgram = "/opt/persona/bin/personad"
)

// quoteMessage is a message as the clients write one with a session picked in the @ menu (web lib/mentions.ts
// sessionQuote, iOS PromptItems.quote, Android sessionQuote): the quote in front, then the user's words.
func quoteMessage(tag, url string) string {
	return `<` + tag + ` kind="context" title="Login fix" url="` + url + `">` +
		"\nAnother session: Login fix (Codex)\nFolder: /code/app\nIt last said: The test now waits for the server.\n</" + tag + ">\n\nWhat did it change?"
}

// The note an Agent gets inside the quote (#13831), in each language the manager gives (prompt_language: empty for
// Chinese, as the peer wrapper takes it), with the node's program and, for a node without an absolute path, without.
func TestGoldenSessionMention(t *testing.T) {
	text := quoteMessage("persona-context", "persona://session/box/"+quotedSession)
	for _, tc := range []struct{ name, program string }{{"session_mention.en", exampleProgram}, {"session_mention.no_program.en", "personad"}} {
		english := sessions.AddMentionNotes(text, "English", tc.program)
		for _, language := range []string{"", "zh-Hans", "简体中文"} {
			if localized := sessions.AddMentionNotes(text, language, tc.program); localized != english {
				t.Fatalf("language %q changed the session mention note", language)
			}
		}
		goldenNode(t, tc.name, english)
	}
}

// The assistant's conversations and guests read quotes with their own tools; an Agent's message gets the note.
func TestOnlyAgentsGetTheSessionMentionNote(t *testing.T) {
	n, _, _, _ := guideNode(t, false)
	ctx := context.Background()
	text := quoteMessage("persona-context", "persona://session/box/"+quotedSession)
	if got := n.withSessionMentions(ctx, sidA, text); got == text || !strings.Contains(got, "a2a_read") {
		t.Fatalf("the Agent's message was not noted:\n%s", got)
	}
	const assistant, guest = "11111111-2222-3333-4444-000000000021", "11111111-2222-3333-4444-000000000022"
	n.mu.Lock()
	n.procs[assistant] = &assistantProc{id: assistant, agent: "claude", exited: make(chan struct{})}
	n.mu.Unlock()
	n.state.Put(guest, sessions.Record{Guest: []string{"meeting_lines"}})
	for _, id := range []string{assistant, guest} {
		if got := n.withSessionMentions(ctx, id, text); got != text {
			t.Fatalf("%s got the note:\n%s", id, got)
		}
	}
}

// The note goes in before the send is recorded for its echo (echo.go): the transcript's line holds it, and is still
// tied to the message's client_msg_id, so the app's bubble is not left pending. It names the node's own program.
func TestSendNotesASessionQuoteBeforeItsEcho(t *testing.T) {
	n, f, home, cwd := guideNode(t, true)
	guidePane(t, f, home, cwd, func(int) string { return "" })
	var mu sync.Mutex
	typed := ""
	f.after(func(c herdrCall) {
		if c.Method != "agent.prompt" {
			return
		}
		text := str(c.Params["text"])
		mu.Lock()
		typed = text
		mu.Unlock()
		line, _ := json.Marshal(map[string]any{"type": "user", "timestamp": time.Now().UTC().Format(time.RFC3339Nano), "cwd": cwd,
			"message": map[string]any{"role": "user", "content": text}})
		appendTranscript(t, home, cwd, sidA, string(line))
	})
	text := quoteMessage("persona-context", "persona://session/box/"+quotedSession)
	if _, err := request(t, n, "session.send", map[string]any{"session_id": sidA, "text": text, "client_msg_id": "msg-quote",
		"prompt_language": "English"}); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	got := typed
	mu.Unlock()
	program, _ := json.Marshal(n.bin)
	if !strings.Contains(got, "This quote shows only part of another Persona conversation") ||
		!strings.Contains(got, `{"machine_id":"box","session_id":"`+quotedSession+`"}`) ||
		!strings.Contains(got, "Executable (JSON string, decode as a path and quote for your terminal's shell): "+string(program)) ||
		!strings.HasSuffix(got, "</persona-context>\n\nWhat did it change?") {
		t.Fatalf("typed:\n%s", got)
	}
	if check := n.checkEcho(context.Background(), sidA, "msg-quote"); check.state != proto.EchoSeen {
		t.Fatalf("the noted line was not tied to its client_msg_id: %v", check.state)
	}
}

// notedQuote is quoteMessage's session quote as n notes it for an Agent in English: the text every path below must
// deliver.
func notedQuote(t *testing.T, n *Node) (text, noted string) {
	t.Helper()
	text = quoteMessage("persona-context", "persona://session/box/"+quotedSession)
	noted = sessions.AddMentionNotes(text, "English", cmp.Or(n.bin, n.exe))
	if noted == text || !strings.Contains(noted, "a2a_read") {
		t.Fatalf("no note to expect:\n%s", noted)
	}
	return text, noted
}

// A runtime's session (Paseo's bridge, the pi family's and OpenCode's extensions: runtimes_calls.go) gets the note in
// the text the node hands the runtime.
func TestRuntimeSessionGetsTheSessionMentionNote(t *testing.T) {
	n, _ := runtimeNode(t)
	host := dialRuntime(t, n, dshHello())
	_ = host.peer.Notify("runtime.sessions", map[string]any{"sessions": []map[string]any{{"session_id": "session-quote", "status": "idle"}}})
	waitFor(t, "listed", func() bool { _, ok := listed(t, n)["session-quote"]; return ok })
	text, noted := notedQuote(t, n)
	if _, err := nodeCall(t, n, "session.send", map[string]any{"session_id": "session-quote", "text": text, "client_msg_id": "m-quote",
		"prompt_language": "English"}); err != nil {
		t.Fatal(err)
	}
	sent := host.got("session.send")
	var p struct {
		Text        string `json:"text"`
		ClientMsgID string `json:"client_msg_id"`
	}
	if len(sent) != 1 || json.Unmarshal(sent[0], &p) != nil || p.Text != noted || p.ClientMsgID != "m-quote" {
		t.Fatalf("the runtime got %s", sent)
	}
}
