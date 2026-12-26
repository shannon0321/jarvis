package wsrelay

import (
	"context"
	"errors"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestReplayCatchUpUsesCoveredSequenceAndCapsPages(t *testing.T) {
	const since = 10
	covered := since
	pages := 0
	b := Backlog{
		View: func() (bool, bool, bool) { return true, true, true },
		Read: func(ctx context.Context, params map[string]any) (BacklogPage, error) {
			if _, ok := ctx.Deadline(); !ok {
				t.Fatal("backlog read has no deadline")
			}
			if params["session_id"] != "session" || params["after_seq"] != covered || params["lazy_images"] != true {
				t.Fatalf("read params = %v, want session, after_seq %d and lazy images", params, covered)
			}
			if params["turns"] != 2 || params["fold_work"] != nil || params["visible_exchanges"] != nil {
				t.Fatalf("catch-up got an initial-view option: %v", params)
			}
			page := BacklogPage{
				Items:     []proto.Item{{Seq: covered + 1}},
				MoreAfter: true,
				ToSeq:     new(covered + 3),
			}
			page.Stamp = func(frame map[string]any) map[string]any {
				frame["from_seq"], frame["to_seq"] = covered, *page.ToSeq
				return frame
			}
			return page, nil
		},
		Project: func(items []proto.Item) []proto.Item { return items },
		Queue: func(frame map[string]any) bool {
			pages++
			if frame["from_seq"] != covered || frame["to_seq"] != covered+3 ||
				frame["machine_id"] != "machine" || frame["session_id"] != "session" ||
				frame["type"] != "items" || frame["backlog"] != true || frame["has_more"] != nil {
				t.Fatalf("unexpected catch-up frame: %v", frame)
			}
			if (frame["more_after"] == true) != (pages == BacklogPages) {
				t.Fatalf("page %d: more_after = %v", pages, frame["more_after"])
			}
			covered += 3
			return true
		},
	}
	if !b.Replay(t.Context(), [2]string{"machine", "session"}, since) || pages != BacklogPages {
		t.Fatalf("replayed %d pages, want %d", pages, BacklogPages)
	}
}

func TestReplaySendsFailureForTheRequestedSubscription(t *testing.T) {
	failedRead := errors.New("read failed")
	sent := false
	b := Backlog{
		View: func() (bool, bool, bool) { return false, false, false },
		Read: func(context.Context, map[string]any) (BacklogPage, error) {
			return BacklogPage{}, failedRead
		},
		Failure: func(err error) map[string]any {
			if err != failedRead {
				t.Fatalf("failure = %v, want %v", err, failedRead)
			}
			return map[string]any{"code": "read_failed"}
		},
		Send: func(frame any) {
			sent = true
			msg := frame.(map[string]any)
			if msg["type"] != "error" || msg["machine_id"] != "machine" ||
				msg["session_id"] != "session" || msg["code"] != "read_failed" {
				t.Fatalf("failure frame = %v", msg)
			}
		},
	}
	if b.Replay(t.Context(), [2]string{"machine", "session"}, 0) || !sent {
		t.Fatal("failed read should send an error frame and stop replay")
	}
}
