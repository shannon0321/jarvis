package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/readsize"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/readview"
)

// Ten long exchanges with work still arriving after the last answer.
func agentReadItems() []proto.Item {
	items := make([]proto.Item, 1000)
	for i := range items {
		it := &items[i]
		it.Seq, it.ID = i+1, fmt.Sprintf("item-%d", i+1)
		switch i % 100 {
		case 0:
			it.Kind, it.Role, it.Text = proto.KindText, "user", "Check the build."
		case 50:
			it.Kind, it.Role, it.Text = proto.KindText, "assistant", "The build passed."
		default:
			it.ToolUseID = fmt.Sprintf("call-%d", i/2)
			if i%2 == 0 {
				it.Kind, it.ToolName = proto.KindToolUse, "Bash"
				it.ToolInput = json.RawMessage(`{"command":"go test ./pkg"}`)
			} else {
				it.Kind, it.Text = proto.KindToolResult, "ok example.com/pkg"
			}
		}
	}
	return items
}

// Serve pre-encoded pages so the benchmark includes decoding, filtering and
// cursor advancement without timing a simulated node's JSON encoder.
type agentReadHub struct {
	Hub
	turns, after map[int]json.RawMessage
}

func (h agentReadHub) DeviceCall(_ context.Context, call DeviceCall) (json.RawMessage, error) {
	var p struct {
		Turns int  `json:"turns"`
		After *int `json:"after_seq"`
	}
	if err := json.Unmarshal(call.Params, &p); err != nil {
		return nil, err
	}
	if p.After != nil {
		return h.after[*p.After], nil
	}
	return h.turns[p.Turns], nil
}

func longAgentReadService(t testing.TB, items []proto.Item) *Service {
	t.Helper()
	page := func(start, end int) json.RawMessage {
		raw, err := json.Marshal(readsize.Page{Items: items[start:end], ToSeq: &end, History: "gen", MoreAfter: end < len(items)})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	h := agentReadHub{
		Hub:   newFakeHub(),
		turns: map[int]json.RawMessage{2: page(800, 1000), 6: page(400, 1000)},
		after: make(map[int]json.RawMessage),
	}
	for after := 600; after < len(items); after += readsize.SinceSeqPageLimit {
		h.after[after] = page(after, min(len(items), after+readsize.SinceSeqPageLimit))
	}
	return New(Options{Hub: h})
}

func BenchmarkAgentReadLong(b *testing.B) {
	s := longAgentReadService(b, agentReadItems())
	var book readview.Book
	scope := book.Bind(b.Context(), "reader", "agent")
	for _, tc := range []struct {
		name string
		q    readsize.Query
	}{
		{"brief", readsize.Query{Brief: true, Scope: scope}},
		{"turns6", readsize.Query{Turns: 6}},
		{"since600", readsize.Query{Since: new(600)}},
		{"briefSince600", readsize.Query{Since: new(600), Brief: true}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				out, err := s.readAgentPage(b.Context(), "box", "agent", tc.q, "Agent", "", false)
				if err != nil || !strings.Contains(out, "next_seq: 1000\n") || !strings.Contains(out, "The build passed.") {
					b.Fatalf("read: %.150s, %v", out, err)
				}
			}
		})
	}
}

// A single canonical page is the reference for the same items delivered
// across ten fetches. Keep the tool call and its image on different pages.
func TestAgentReadLongMatchesOnePage(t *testing.T) {
	items := agentReadItems()
	items[639] = proto.Item{Seq: 640, Kind: proto.KindToolUse, ToolName: "Read", ToolUseID: "chart", ToolInput: json.RawMessage(`{"file_path":"/work/chart.png"}`)}
	items[640] = proto.Item{Seq: 641, ID: "image", Kind: proto.KindImage, ToolUseID: "chart"}
	items[951] = proto.Item{Seq: 951, Kind: proto.KindThinking, Text: "Reviewing"}
	items[952] = proto.Item{Seq: 951, ID: "second", Kind: proto.KindText, Role: "assistant", Text: "All checks passed."}
	items[998] = proto.Item{Seq: 999, ID: "later", Kind: proto.KindText, Role: "assistant", Text: "In progress", Narration: true}
	s := longAgentReadService(t, items)
	var book readview.Book
	scope := book.Bind(t.Context(), "reader", "agent")
	for _, tc := range []struct {
		query readsize.Query
		start int
	}{
		{readsize.Query{Brief: true, Scope: scope}, 800},
		{readsize.Query{Brief: true, Full: true, Scope: scope}, 800},
		{readsize.Query{Turns: 6}, 400},
		{readsize.Query{Since: new(600), History: "gen"}, 600},
		{readsize.Query{Since: new(600), Brief: true}, 600},
		{readsize.Query{Since: new(600), Full: true, IncludeToolOutput: true}, 600},
	} {
		page := readsize.Page{Items: items[tc.start:], ToSeq: new(1000), History: "gen"}
		want := page.Render(tc.query, "Agent", "observed", func(id string) string { return "/s/box/agent?at=" + id })
		got, err := s.readAgentPage(t.Context(), "box", "agent", tc.query, "Agent", "observed", false)
		if err != nil || got != want {
			t.Errorf("brief=%t turns=%d full=%t start=%d: %v, got %d bytes %.180q, want %d bytes %.180q", tc.query.Brief, tc.query.Turns, tc.query.Full, tc.start, err, len(got), got, len(want), want)
		}
	}
}

func TestAgentReadStopsAtHistoryGaps(t *testing.T) {
	for _, brief := range []bool{false, true} {
		t.Run(fmt.Sprintf("brief=%t", brief), func(t *testing.T) {
			after := map[int]json.RawMessage{
				12: json.RawMessage(`{"history":"gen","from_seq":12,"to_seq":38,"more_after":true,"items":[{"seq":38,"kind":"text","role":"assistant","text":"accepted"}]}`),
				38: json.RawMessage(`{"history":"gen","from_seq":60,"to_seq":111,"items":[{"seq":111,"kind":"text","role":"assistant","text":"past gap"}]}`),
			}
			s := New(Options{Hub: agentReadHub{Hub: newFakeHub(), after: after}})
			var book readview.Book
			q := readsize.Query{Brief: brief, Scope: book.Bind(t.Context(), "reader", "agent")}
			read := func(since int) string {
				t.Helper()
				q.Since, q.History = &since, q.SignedHistory("gen", since)
				got, err := s.readAgentPage(t.Context(), "box", "agent", q, "head", "", false)
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			history := q.SignedHistory("gen", 38)
			if got := read(38); got != "partial: true\nhistory: "+history+"\nhead\n\n" {
				t.Errorf("initial gap after 38: %q", got)
			}
			want := "next_seq: 38\nhistory: " + history + "\nmore_after: true\nhead\n\nAgent: accepted\n\n"
			if got := read(12); got != want {
				t.Errorf("gap after accepted page: %q", got)
			}

			// A retry can include already covered rows. Only the missing completion is new.
			after[38] = json.RawMessage(`{"history":"gen","from_seq":12,"to_seq":60,"more_after":true,"items":[{"seq":38,"kind":"text","role":"assistant","text":"accepted"},{"seq":47,"kind":"text","role":"assistant","text":"completed"}]}`)
			after[60] = json.RawMessage(`{"history":"gen","from_seq":38,"to_seq":111,"items":[{"seq":47,"kind":"text","role":"assistant","text":"completed"},{"seq":111,"kind":"tool_result","text":"ok"}]}`)
			want = "next_seq: 111\nhistory: " + q.SignedHistory("gen", 111) + "\nhead\n\nAgent: completed\n\n"
			if got := read(38); got != want {
				t.Errorf("overlapping recovery: %q", got)
			}
		})
	}
}
