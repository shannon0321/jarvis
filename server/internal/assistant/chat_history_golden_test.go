package assistant

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// Synthetic data only. Sparse source positions exercise large offsets without
// requiring thousands of unrelated records. Every row goes through SQLite.
func TestChatHistoryGolden(t *testing.T) {
	var g struct {
		Frozen, Rounds, PageTurns    int
		Owners                       []string
		Checkpoint, Upload, Delivery string
		Shot                         struct{ File, Call, Result, Picture string }
	}
	data, err := os.ReadFile("../../../spec/fixtures/chat-history/golden.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(data, &g); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	s, f, d, _ := logicalPairAt(t, g.Frozen, "agy", "agy")
	second := activatePair(t, d)
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(d.ResolveConversationSwitch(ctx, "server", "side-chat", "operation", "accepted", ""))
	op := managerstore.ConversationSwitch{OperationID: "next", ExpectedEpoch: second.Epoch, SourceSegment: "two", Request: json.RawMessage("{}")}
	check(d.BeginConversationSwitch(ctx, "server", "side-chat", op))
	end := g.Rounds*2 + 5
	check(d.PrepareConversationSegment(ctx, "server", "side-chat", "next", conversationlog.Segment{ID: "three", MachineID: "server", SessionID: "third-chat", Engine: "agy", SourceHistory: "h3"}, end))
	check(d.ActivateConversationSegment(ctx, "server", "side-chat", "next", second.Epoch))
	c, err := d.LogicalConversation(ctx, "server", "side-chat")
	check(err)
	if len(c.Segments) != 3 || c.Segments[2].Offset != g.Frozen+end {
		t.Fatalf("unexpected segments: %+v", c.Segments)
	}
	f.setSessions("server", proto.Session{SessionID: "third-chat", Assistant: true, Agent: "agy", Rev: 100})
	put := func(sid, h string, last int, items []proto.Item) {
		t.Helper()
		check(d.PutConversationPage(ctx, conversationlog.ConversationPage{MachineID: "server", SessionID: sid, History: h, Revision: 100, Tail: true, ThroughSeq: last, Items: items}))
	}
	text := func(n int, role, body string) proto.Item {
		return proto.Item{ID: fmt.Sprintf("row-%d", n), Seq: n, Role: role, Kind: proto.KindText, Text: body}
	}
	output := strings.Repeat("\u754c", 24001)
	evidence := []proto.Item{
		text(1, "user", g.Owners[0]),
		{ID: "call", Seq: g.Frozen - 3, Role: "assistant", Kind: proto.KindToolUse, ToolName: "read", ToolUseID: "read"},
		{ID: "output", Seq: g.Frozen - 2, Role: "user", Kind: proto.KindToolResult, ToolUseID: "read", Text: output, Outcome: &proto.ToolOutcome{Status: proto.OutcomeOK}},
		text(g.Frozen-1, "assistant", "Read."),
		text(g.Frozen, "user", g.Owners[1]),
		text(g.Frozen+1, "user", "Private tail"),
	}
	refs := transcript.SummaryReferences(evidence, "side-chat", "h1")
	if len(refs) != 1 || !json.Valid(refs[0]) || !strings.Contains(string(refs[0]), strings.Repeat("\u754c", 96)) {
		t.Fatal("invalid 512-byte result summary")
	}
	put("side-chat", "h1", g.Frozen+1, evidence)
	decision := prompts.RenderDecisionWake(prompts.DecisionResumeWake, "Resume the review.")
	resumeID := prompts.DecisionReceiptID(decision)
	check(d.PutTranscriptReceipt(ctx, "server", "side-chat", resumeID, proto.TranscriptReceipt{Decisions: []proto.ResumedDecision{{ID: "example", Answer: g.Owners[1]}}}))
	check(d.PutTranscriptReceipt(ctx, "server", "side-chat", g.Checkpoint, proto.TranscriptReceipt{Handoff: &proto.SessionHandoff{Checkpoint: g.Checkpoint, FromSegment: "one", ToSegment: "two", Reason: "automatic"}}))
	handoff := fmt.Sprintf("<persona-context kind=\"rollover\" checkpoint=\"%s\">\nSummary\n</persona-context>\n", g.Checkpoint)
	if prompts.RolloverCheckpoint(handoff) != g.Checkpoint {
		t.Fatal("bad synthetic checkpoint")
	}
	sketch := text(3, "user", g.Owners[2]+"\n<attached_images>\n"+g.Upload+"\npath: "+g.Upload+"\n</attached_images>")
	sketch.ID, sketch.ClientMsgID = "3@input#0", g.Delivery
	shot := proto.Item{ID: g.Shot.Picture, Seq: 5, Role: "assistant", Kind: proto.KindImage, ToolUseID: "shot", Image: &proto.Image{Mime: "image/png", Lazy: true}}
	middle := []proto.Item{text(1, "user", handoff), text(2, "user", decision), sketch,
		{ID: "3@input#media0", Seq: 3, Role: "user", Kind: proto.KindImage, ClientMsgID: g.Delivery, Image: &proto.Image{Mime: "image/png", Lazy: true}},
		{ID: g.Shot.Call, Seq: 4, Role: "assistant", Kind: proto.KindToolUse, ToolName: "Read", ToolUseID: "shot", ToolInput: mustMarshalJSON(t, map[string]string{"file_path": g.Shot.File})},
		{ID: g.Shot.Result, Seq: 5, Role: "user", Kind: proto.KindToolResult, ToolUseID: "shot", Text: "Showing a picture", Outcome: &proto.ToolOutcome{Status: proto.OutcomeOK}},
		shot}
	for i := 0; i < g.Rounds; i++ {
		msg := text(6+2*i, "user", "Review progress.")
		msg.Source = &proto.MessageSource{Kind: proto.SourceSupervision}
		msg.Queued = true
		middle = append(middle, msg, text(msg.Seq+1, "assistant", "Checked."))
	}
	put("target-chat", "h2", end+1, append(middle, text(end+1, "user", "Private tail")))
	put("third-chat", "h3", 0, nil)
	// A prior reader marked replies as prompts and missed real prompts.
	_, err = d.Exec(ctx, "UPDATE conversation_items SET exchange_boundary=(seq % 2 != 0) WHERE session_id IN ('side-chat','target-chat')")
	check(err)
	var all []proto.Item
	before := 0
	for pageNo := 0; ; pageNo++ {
		if pageNo > g.Rounds {
			t.Fatal("cursor failed to finish")
		}
		params, err := json.Marshal(map[string]any{"session_id": c.SessionID, "before_seq": before, "turns": g.PageTurns, "visible_exchanges": true, "lazy_images": true})
		check(err)
		raw, handled, err := s.logicalCall(ctx, "server", DeviceSessionItems, params)
		check(err)
		if !handled || !json.Valid(raw) || !utf8.Valid(raw) {
			t.Fatalf("invalid page %d", pageNo)
		}
		wire, err := rpc.Marshal(raw)
		check(err)
		var page historyPage
		check(json.Unmarshal(wire, &page))
		if page.History != c.History || page.Partial || page.FromSeq == nil || page.ToSeq == nil || page.HasMore == nil {
			t.Fatalf("page %d lost coverage, partial=%t", pageNo, page.Partial)
		}
		wantTo := g.Frozen + end
		if before > 0 {
			wantTo = before - 1
		}
		if *page.ToSeq != wantTo || *page.FromSeq >= wantTo {
			t.Fatalf("cursor %d: %d..%d", before, *page.FromSeq, *page.ToSeq)
		}
		if pageNo == 0 {
			if len(page.Items) == 0 {
				t.Fatal("empty successor hid the frozen tail")
			}
			for _, it := range page.Items {
				if it.Role == "user" && (it.Source == nil || it.Source.Kind != proto.SourceSupervision) {
					t.Fatal("initial window must contain only automated input")
				}
			}
		}
		all = append(page.Items, all...)
		before = *page.FromSeq + 1
		if !*page.HasMore {
			break
		}
	}
	var owners []string
	var replies, decisions, handoffs, images, outputs int
	seen := map[string]bool{}
	for _, it := range all {
		if seen[it.ID] || it.Text == "Private tail" {
			t.Fatalf("duplicate or past freeze: %q", it.ID)
		}
		seen[it.ID] = true
		switch {
		case strings.HasSuffix(it.ID, ":"+g.Shot.Result):
		case it.Kind == proto.KindToolResult:
			outputs++
			if it.FullSize != len(output) || len(it.Text) != 4095 || !strings.HasPrefix(output, it.Text) {
				t.Fatalf("4 KiB preview %d/%d", len(it.Text), it.FullSize)
			}
		case it.Kind == proto.KindImage:
			images++
		case it.Source != nil && it.Source.Kind == proto.SourceSupervision:
			replies++
		case it.Text == decision:
			if it.Receipt == nil || len(it.Receipt.Decisions) != 1 || it.Receipt.Decisions[0].Answer != g.Owners[1] {
				t.Error("missing decision receipt")
			}
			decisions++
		case it.Text == handoff:
			if it.Receipt == nil || it.Receipt.Handoff == nil || it.Receipt.Handoff.Checkpoint != g.Checkpoint {
				t.Error("missing handoff receipt")
			}
			handoffs++
		case it.Role == "user":
			if it.Receipt != nil {
				t.Error("ordinary marker text acquired a receipt")
			}
			owners = append(owners, strings.SplitN(it.Text, "\n", 2)[0])
		}
	}
	if before != 1 || !slices.Equal(owners, g.Owners) || replies != g.Rounds || decisions != 1 || handoffs != 1 || outputs != 1 || images != 2 || len(all) != len(evidence)-1+len(middle) {
		t.Fatalf("before %d inputs %q review=%d decision=%d handoff=%d output=%d images=%d items=%d", before, owners, replies, decisions, handoffs, outputs, images, len(all))
	}

	// The apps ask for a picture by its public address: the segment's own computer answers it by the native one, and
	// what it says of a file that is gone arrives as that.
	address := "segment:two:" + g.Shot.Picture
	if !seen[address] {
		t.Fatalf("no picture at %s", address)
	}
	picture := func() (proto.Image, error) {
		params := mustMarshalJSON(t, map[string]any{"session_id": c.SessionID, "item_id": address})
		raw, handled, err := s.logicalCall(ctx, "server", "session.image", params)
		var image proto.Image
		if err == nil && (!handled || json.Unmarshal(raw, &image) != nil) {
			t.Fatalf("unreadable answer (handled %t): %s", handled, raw)
		}
		return image, err
	}
	var asked struct {
		Session string `json:"session_id"`
		Item    string `json:"item_id"`
	}
	f.answerNode("session.item", func(string, json.RawMessage) (any, error) { return shot, nil })
	f.answerNode("session.image", func(_ string, raw json.RawMessage) (any, error) {
		check(json.Unmarshal(raw, &asked))
		return proto.Image{Mime: "image/png", Data: "cGljdHVyZQ=="}, nil
	})
	image, err := picture()
	if err != nil || image.Data != "cGljdHVyZQ==" || asked.Session != "target-chat" || asked.Item != g.Shot.Picture {
		t.Fatalf("picture %+v, %v, asked for %+v", image, err, asked)
	}
	f.answerNode("session.image", func(string, json.RawMessage) (any, error) {
		return nil, &rpc.Error{Code: proto.CodeNotFound, Message: "no item"}
	})
	var gone *rpc.Error
	if _, err := picture(); !errors.As(err, &gone) || gone.Code != proto.CodeNotFound {
		t.Fatalf("a file that is gone: %v", err)
	}
}
