package channels

import (
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/channel"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// RunTranscript tracks the portion of a followed transcript belonging to a
// run. The watcher serializes changes with its live progress.
type RunTranscript struct {
	from, upTo int
	looked     time.Time
}

func (t *RunTranscript) Located() bool { return t.from != 0 }

func (t *RunTranscript) ResetPosition() { t.from, t.upTo = 0, 0 }

func (t *RunTranscript) ShouldLocate(now time.Time) bool {
	if t.Located() || now.Sub(t.looked) < channel.ProgressEvery {
		return false
	}
	t.looked = now
	return true
}

// Note excludes earlier items, recognizes an unrelated owner turn, and
// reports whether an assistant text item replaced the live delta.
func (t *RunTranscript) Note(r *channel.Run, items []proto.Item) (unrelated, clearDelta bool) {
	items = slices.DeleteFunc(slices.Clone(items), func(it proto.Item) bool { return it.Seq <= max(r.Base, t.upTo) })
	if r.Held && channel.UnrelatedHeldTurn(items) {
		return true, false
	}
	if !t.Located() {
		i, ok := r.Find(items, nil)
		if !ok || len(items) == 0 {
			return false, false
		}
		items, t.from = items[i:], max(items[i].Seq, 1)
	}
	for _, it := range items {
		t.upTo = it.Seq
		clearDelta = clearDelta || it.Kind == proto.KindText && it.Role == "assistant"
	}
	return false, clearDelta
}
