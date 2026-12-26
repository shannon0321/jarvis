package wsrelay

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// BacklogPages bounds catch-up. The client resumes from the last sequence sent.
const BacklogPages = 8

// BacklogPage carries the node's items and the span used in the outgoing frame.
type BacklogPage struct {
	Items     []proto.Item `json:"items"`
	HasMore   bool         `json:"has_more"`
	MoreAfter bool         `json:"more_after"`
	Partial   bool         `json:"partial,omitempty"`

	Stamp func(map[string]any) map[string]any `json:"-"`
	ToSeq *int                                `json:"-"`
}

// Backlog supplies transcript reads, projection and queue admission.
type Backlog struct {
	View    func() (lazy, fold, visibleExchanges bool)
	Read    func(context.Context, map[string]any) (BacklogPage, error)
	Project func([]proto.Item) []proto.Item
	Queue   func(map[string]any) bool
	Failure func(error) map[string]any
	Send    func(any)
	Deleted func()
}

// Replay reads and queues the initial page or a bounded catch-up.
func (b Backlog) Replay(ctx context.Context, address [2]string, since int) bool {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	lazy, fold, visibleExchanges := b.View()
	mid, sid := address[0], address[1]
	after := since
	for page := 0; ; page++ {
		params := map[string]any{"session_id": sid, "turns": 2, "lazy_images": lazy}
		if since > 0 {
			params["after_seq"] = after
		} else if fold {
			params["fold_work"] = true
		}
		if since == 0 && visibleExchanges {
			params["turns"], params["visible_exchanges"] = 6, true
		}
		res, err := b.Read(ctx, params)
		if err != nil {
			failure := b.Failure(err)
			failure["type"], failure["machine_id"], failure["session_id"] = "error", mid, sid
			b.Send(failure)
			return false
		}
		res.Items = b.Project(res.Items)
		if lazy {
			res.Items = proto.WithoutImageData(res.Items)
		}
		out := res.Stamp(map[string]any{"type": "items", "machine_id": mid, "session_id": sid, "items": res.Items, "backlog": true})
		if res.Partial {
			out["partial"] = true
		}
		if since == 0 {
			out["has_more"] = res.HasMore
		}
		more := since > 0 && res.MoreAfter && len(res.Items) > 0
		if more && page+1 >= BacklogPages {
			out["more_after"] = true
			more = false
		}
		if !b.Queue(out) {
			b.Deleted()
			return false
		}
		if !more {
			return true
		}
		after = res.Items[len(res.Items)-1].Seq
		if res.ToSeq != nil && *res.ToSeq > after {
			after = *res.ToSeq
		}
	}
}
