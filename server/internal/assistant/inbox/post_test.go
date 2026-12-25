package inbox

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func postHub(t *testing.T) *inboxHub {
	t.Helper()
	h := newInboxHub(t)
	if err := h.Ready(context.Background()); err != nil {
		t.Fatal(err)
	}
	waitNeedsYouIdle(t, h.Domain)
	return h
}

func postItems(h *inboxHub) (out []*InboxItem) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, it := range h.items {
		if it.Source == inboxPostSource {
			out = append(out, it)
		}
	}
	return out
}

func TestInboxPostMakesAGenericRow(t *testing.T) {
	ctx := context.Background()
	h := postHub(t)
	if _, err := h.Post(ctx, "m1", "s1", PostArgs{Title: "Price drop", Summary: "20% off until Sunday", Tier: "action",
		Reason: "you asked to hear about drops"}, "/session", time.Now()); err != nil {
		t.Fatalf("post: %v", err)
	}
	items := postItems(h)
	if len(items) != 1 {
		t.Fatalf("%d rows", len(items))
	}
	it := items[0]
	if it.Connector == nil || it.Connector.Thread != "m1/s1" || it.Account != inboxPostSource || it.Tier != TierAction || it.Title != "Price drop" ||
		it.Reason != "you asked to hear about drops" || !it.open() || it.Count != 1 || it.Summary == "" {
		t.Fatalf("row %+v connector %+v", it, it.Connector)
	}
	if it.Sender != "" || it.Summary != "20% off until Sunday" || it.Context != "Price drop\n20% off until Sunday" {
		t.Fatalf("no sender (the Assistant tag says who), the summary is the whole text and the context only title and summary: %q %q %q", it.Sender, it.Summary, it.Context)
	}
	if it.Kind != inboxPostKind || it.Connector.Label == "" || it.AccountName == "" {
		t.Fatalf("an unknown source draws as a generic row: kind %q label %q name %q", it.Kind, it.Connector.Label, it.AccountName)
	}
}

// A post's text is the assistant's Markdown (#9041): the row keeps it, line breaks and all, as body for the detail, and
// says it without the marks on one line wherever a line is drawn (summary, preview, the chain's received message).
func TestInboxPostKeepsMarkdownInBody(t *testing.T) {
	ctx := context.Background()
	h := postHub(t)
	md := "**Morning briefing · Mon**\nToday: one tutorial.\n\n## Classes\n- **Tutorial: 10:30–12:20**, room B2\n- Short quiz, `no` make-up\n"
	if _, err := h.Post(ctx, "m1", "s1", PostArgs{Title: "Morning briefing", Summary: md, Reason: "daily"}, "/session", time.Now()); err != nil {
		t.Fatal(err)
	}
	items := postItems(h)
	if len(items) != 1 {
		t.Fatalf("%d rows", len(items))
	}
	it := items[0]
	if it.Body != strings.TrimSpace(md) {
		t.Fatalf("body is the Markdown as written: %q", it.Body)
	}
	const plain = "Morning briefing · Mon Today: one tutorial. Classes Tutorial: 10:30–12:20, room B2 Short quiz, no make-up"
	if it.Summary != plain || it.Preview != plain {
		t.Fatalf("summary and preview are its words on one line:\n%q\n%q", it.Summary, it.Preview)
	}
	if it.Context != "Morning briefing\n"+strings.TrimSpace(md) {
		t.Fatalf("the context keeps the Markdown for the assistant: %q", it.Context)
	}
	var said []string
	for _, e := range it.Chain {
		if e.Kind == ChainReceived {
			for _, m := range e.Messages {
				said = append(said, m.Text)
			}
		}
	}
	if len(said) != 1 || said[0] != plain {
		t.Fatalf("the chain's received message says the words: %q", said)
	}
	raw, err := json.Marshal(it.listed())
	if err != nil || !strings.Contains(string(raw), `"body":"**Morning briefing`) {
		t.Fatalf("the list carries body, so the detail draws it at once: %s %v", raw, err)
	}

	// A long briefing: the summary is cut for the row, the body keeps all of it.
	long := "# Weekly\n" + strings.Repeat("- **item** with a few words\n", 60)
	if _, err := h.Post(ctx, "m1", "s2", PostArgs{Title: "Weekly", Summary: long, Reason: "weekly"}, "/session", time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, it := range postItems(h) {
		if it.Title != "Weekly" {
			continue
		}
		if it.Body != strings.TrimSpace(long) || len([]rune(it.Summary)) != inboxPostSummaryMax+1 || !strings.HasSuffix(it.Summary, "…") ||
			strings.ContainsAny(it.Summary, "*#") {
			t.Fatalf("long: body %d runes, summary %q", len([]rune(it.Body)), it.Summary)
		}
	}
}

func TestInboxPostRepeatUpdatesOneRow(t *testing.T) {
	ctx := context.Background()
	h := postHub(t)
	now := time.Now()
	a := PostArgs{Title: "Briefing", Summary: "first", Reason: "daily"}
	if _, err := h.Post(ctx, "m1", "s1", a, "/session", now); err != nil {
		t.Fatal(err)
	}
	// Handled meanwhile: the repeat opens it again with the newest content.
	h.mu.Lock()
	for _, it := range h.items {
		if it.Source == inboxPostSource {
			it.done(now, "user")
		}
	}
	h.mu.Unlock()
	a.Summary = "second"
	got, err := h.Post(ctx, "m1", "s1", a, "/session", now.Add(10*time.Minute))
	if err != nil || !got.Updated {
		t.Fatalf("repeat: %+v %v", got, err)
	}
	items := postItems(h)
	if len(items) != 1 || !items[0].open() || !strings.Contains(items[0].Context, "second") || items[0].Read {
		t.Fatalf("one row, open, newest content: %d %+v", len(items), items)
	}
	// Past the window: a row of its own; another conversation: another row.
	if got, err := h.Post(ctx, "m1", "s1", a, "/session", now.Add(10*time.Minute+inboxPostWindow+time.Minute)); err != nil || got.Updated {
		t.Fatalf("after the window: %+v %v", got, err)
	}
	if _, err := h.Post(ctx, "m1", "s2", a, "/session", now); err != nil {
		t.Fatal(err)
	}
	if n := len(postItems(h)); n != 3 {
		t.Fatalf("%d rows, want 3", n)
	}
}
