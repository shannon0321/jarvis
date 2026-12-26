package wsrelay

import (
	"encoding/json"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// QueueSubscribers encodes the value once, when a subscribed client needs it.
func QueueSubscribers[C comparable](clients map[C]struct{}, v any, subscribed func(C) bool, queue func(C, []byte) bool) {
	var body []byte
	for c := range clients {
		if !subscribed(c) {
			continue
		}
		if body == nil {
			var err error
			if body, err = json.Marshal(v); err != nil {
				return
			}
		}
		queue(c, body)
	}
}

// ItemDelivery pairs a pending frame with the client whose view it encodes.
type ItemDelivery[C any] struct {
	Client C
	Body   []byte
}

// ItemFanout supplies the reader-specific item projection and the shared transcript encoder.
type ItemFanout[C any, F comparable] struct {
	Reader  func(C) (form F, lazy, subscribed bool)
	Project func(F, []proto.Item) []proto.Item
	Stamp   func(map[string]any) map[string]any
	Encode  func(any) ([]byte, error)
}

// Frames encodes one frame per distinct reader view. The caller commits
// deliveries against the current subscriptions after projection.
func (f ItemFanout[C, F]) Frames(clients []C, address [2]string, items []proto.Item, moreAfter bool) []ItemDelivery[C] {
	type view struct {
		form F
		lazy bool
	}
	msgs := map[view][]byte{}
	var deliveries []ItemDelivery[C]
	for _, c := range clients {
		form, lazy, subscribed := f.Reader(c)
		if !subscribed {
			continue
		}
		key := view{form, lazy}
		body, encoded := msgs[key]
		if !encoded {
			its := f.Project(form, items)
			if lazy {
				its = proto.WithoutImageData(its)
			}
			out := f.Stamp(map[string]any{"type": "items", "machine_id": address[0], "session_id": address[1], "items": its})
			if moreAfter {
				out["more_after"] = true
			}
			body, _ = f.Encode(out)
			msgs[key] = body
		}
		deliveries = append(deliveries, ItemDelivery[C]{c, body})
	}
	return deliveries
}
