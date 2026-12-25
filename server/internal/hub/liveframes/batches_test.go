package liveframes

import (
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestTextBatchKeepsFirstTokenAndTurnChangesImmediate(t *testing.T) {
	t.Parallel()
	b := make(Batches)
	key := [2]string{"machine", "session"}
	delta := func(text string, turn, rev uint32) proto.SessionTextDelta {
		return proto.SessionTextDelta{SessionID: key[1], Text: text, LiveAnchor: proto.LiveAnchor{Turn: turn, Rev: rev}}
	}
	first := delta("First", 1, 1)
	if deferred, ticket := b.Offer(key, proto.SessionTextDelta{}, first); deferred || ticket != nil {
		t.Fatal("the first token waited for a batch")
	}
	deferred, ticket := b.Offer(key, first, delta("First extension", 1, 2))
	if !deferred || ticket == nil {
		t.Fatal("extension did not schedule a flush")
	}
	newest := delta("First extension finished", 1, 4)
	if deferred, again := b.Offer(key, first, newest); !deferred || again != nil {
		t.Fatal("extension scheduled a second flush")
	}
	b.Offer(key, first, delta("First extension older", 1, 3))
	if next, ok := b.Take(key, ticket); !ok || next != newest {
		t.Fatalf("flush=%+v want %+v", next, newest)
	}
	_, ticket = b.Offer(key, newest, delta(newest.Text+" extra", 1, 5))
	if deferred, _ := b.Offer(key, newest, delta("Next turn", 2, 1)); deferred {
		t.Fatal("new turn waited for a batch")
	}
	if _, ok := b.Take(key, ticket); ok {
		t.Fatal("stale timer revived text from the old turn")
	}
}

func TestLogicalInputsOrderLiveTextAcrossNativeTurnRestarts(t *testing.T) {
	t.Parallel()
	key := [2]string{"machine", "session"}
	b := make(Batches)
	old := proto.SessionTextDelta{SessionID: key[1], Text: "First", LiveAnchor: proto.LiveAnchor{Turn: 990, Rev: 7, InputSeq: 990}}
	queued := old
	queued.Text, queued.Rev = "First extension", 8
	_, ticket := b.Offer(key, old, queued)
	next := proto.SessionTextDelta{SessionID: key[1], Text: "First token in the new segment", LiveAnchor: proto.LiveAnchor{Turn: 3, Rev: 1, InputSeq: 1003}}
	if deferred, _ := b.Offer(key, old, next); deferred {
		t.Fatal("the first token after rollover was deferred")
	}
	if _, ok := b.Take(key, ticket); ok {
		t.Fatal("the previous segment still had a pending suffix")
	}
	kept, forms := Replace(Keep(nil, key, old), key, next)
	if forms == nil || kept[key] != next {
		t.Fatalf("new input did not replace the previous observation: %+v", kept[key])
	}
	if deferred, ticket := b.Offer(key, next, queued); !deferred || ticket != nil {
		t.Fatal("a delayed observation from the previous segment was scheduled")
	}
	kept, forms = Replace(kept, key, queued)
	if forms != nil || kept[key] != next {
		t.Fatalf("a delayed observation replaced the current input: %+v", kept[key])
	}

	// The next segment can even reuse the same native turn and text prefix.
	reused := next
	reused.InputSeq, reused.Text = 2003, next.Text+" again"
	if deferred, _ := b.Offer(key, next, reused); deferred {
		t.Fatal("a reused native number was batched into the previous segment")
	}
	kept, forms = Replace(kept, key, reused)
	if forms == nil || forms.previous != "" || kept[key] != reused {
		t.Fatalf("reused turn inherited the previous observation: %+v", kept[key])
	}
	retired := next
	retired.Text = ""
	retired.Rev++
	if _, forms := Replace(kept, key, retired); forms != nil {
		t.Fatal("a delayed clear retired a newer input with the same native turn")
	}
	suffix := reused
	suffix.Text, suffix.Rev = reused.Text+" continued", reused.Rev+1
	_, ticket = b.Offer(key, reused, suffix)
	if _, flushed := b.BeforeClear(key, retired); flushed {
		t.Fatal("a delayed clear affected the active suffix")
	}
	if got, ok := b.Take(key, ticket); !ok || got != suffix {
		t.Fatalf("pending suffix=%+v, want %+v", got, suffix)
	}
	legacy := reused
	legacy.InputSeq = 0
	legacy.Rev++
	if kept, forms := Replace(kept, key, legacy); forms == nil || kept[key].InputSeq != 0 {
		t.Fatalf("legacy observation gained a transcript position: %+v", kept[key])
	}
}

func TestRetiringAnchoredTextKeepsTheNativeTurnAndInputPosition(t *testing.T) {
	t.Parallel()
	key := [2]string{"machine", "session"}
	prior := proto.SessionTextDelta{SessionID: key[1], Text: "Previous", LiveAnchor: proto.LiveAnchor{Turn: 4, Rev: 2, InputSeq: 1004}}
	nextInput := proto.Item{ID: "segment:three:input#0", Seq: 2003, Role: "user", Kind: proto.KindText}
	clear, ok := Retirement([]proto.Item{nextInput}, prior, key[1])
	if !ok || clear.Turn != prior.Turn || clear.InputSeq != prior.InputSeq || clear.Text != "" {
		t.Fatalf("retirement: %+v, emitted=%t", clear, ok)
	}
	input := Input{ID: nextInput.ID, Seq: uint32(nextInput.Seq)}
	current := proto.SessionTextDelta{SessionID: key[1], Text: "Current", LiveAnchor: proto.LiveAnchor{Turn: 3, Rev: 1, InputSeq: 2003}}
	if input.Supersedes(current, clear) || !input.Supersedes(prior, current) {
		t.Fatal("input fence ordered frames by their native turn")
	}
	if _, forms := Replace(Keep(nil, key, clear), key, current); forms == nil {
		t.Fatal("retirement refused a lower turn on a newer input")
	}
	frames := FromDelta(key[0], "", current).Frames(false, "")
	if len(frames) != 1 || string(frames[0]) != `{"machine_id":"machine","session_id":"session","text":"Current","type":"delta"}` {
		t.Fatalf("legacy frame changed: %s", frames)
	}
}
