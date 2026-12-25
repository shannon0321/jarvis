package sessions

import (
	"strings"
	"testing"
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

func TestSessionMentionsNoteOnlyLeadingSessionQuotes(t *testing.T) {
	t.Parallel()
	notes := newSessionNotes("English", exampleProgram)
	url := "persona://session/box/" + quotedSession
	for name, text := range map[string]string{
		"no context":     "Look at persona://session/box/" + quotedSession + " please",
		"a forward":      `<persona-context kind="forward" title="Login fix" url="` + url + `?at=item-1" msg="item-1">` + "\nThe words.\n</persona-context>\n\nLook",
		"a query":        quoteMessage("persona-context", url+"?at=item-1"),
		"more path":      quoteMessage("persona-context", url+"/more"),
		"no session":     quoteMessage("persona-context", "persona://session/box/"),
		"another link":   quoteMessage("persona-context", "https://example.com/session/box/"+quotedSession),
		"another kind":   strings.Replace(quoteMessage("persona-context", url), `kind="context"`, `kind="edit"`, 1),
		"data-kind only": strings.Replace(quoteMessage("persona-context", url), `kind="context"`, `data-kind="context"`, 1),
		"kind twice":     strings.Replace(quoteMessage("persona-context", url), `kind="context"`, `kind="context" kind="edit"`, 1),
		"a space":        quoteMessage("persona-context", "persona://session/box/a b"),
		"a quote":        quoteMessage("persona-context", "persona://session/box/a&quot;b"),
		"after words":    "First this.\n\n" + quoteMessage("persona-context", url),
	} {
		if got := notes.apply(text); got != text {
			t.Errorf("%s: changed into\n%s", name, got)
		}
	}

	skill := `<persona-context kind="skill" title="Review" url="" ref="skill-1">` + "\nReview skill\n</persona-context>\n"
	text := skill + quoteMessage("persona-context", url) + "\n"
	text = strings.Replace(text, "\n\nWhat did it change?\n", "\n"+quoteMessage("jarvis-context", "persona://session/mac/runtime.worker-0001"), 1)
	got := notes.apply(text)
	if !strings.HasPrefix(got, skill) {
		t.Fatalf("the skill selection in front changed:\n%s", got)
	}
	first, second := notes.note("English", "box", quotedSession), notes.note("English", "mac", "runtime.worker-0001")
	if strings.Count(got, first) != 1 || strings.Count(got, second) != 1 {
		t.Fatalf("want each quote noted once, got:\n%s", got)
	}
	if !strings.Contains(got, "It last said: The test now waits for the server.\n\n"+first+"\n</persona-context>") ||
		!strings.HasSuffix(got, second+"\n</jarvis-context>\n\nWhat did it change?") {
		t.Fatalf("each note ends its own quote, the user's words stay last:\n%s", got)
	}
	// Sent again (an edited or compacted resend), in another language: the note is not added twice.
	if again := newSessionNotes("简体中文", exampleProgram).apply(got); again != got {
		t.Fatalf("a noted quote changed when sent again:\n%s", again)
	}
}
