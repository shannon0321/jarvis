package rollover

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// A node older than native segments starts the main conversation again under a new id (LegacySegmentPeer). What reaches
// the old one between the request and the switch is sent on to the new one.

// Watermark pins the transcript position and timestamp when rollover was requested so
// asynchronous messages arriving during the cutover window can be replayed with zero loss.
type Watermark struct {
	LastSeq     int
	CapturedAt  time.Time
	SeenItemIDs map[string]struct{}
}

func watermarkOf(items []proto.Item, now time.Time) Watermark {
	wm := Watermark{CapturedAt: now.UTC(), SeenItemIDs: make(map[string]struct{}, len(items))}
	for _, it := range items {
		wm.LastSeq = max(wm.LastSeq, it.Seq)
		if it.ID != "" {
			wm.SeenItemIDs[it.ID] = struct{}{}
		}
		if at := it.TS.UTC(); !it.TS.IsZero() && at.After(wm.CapturedAt) {
			wm.CapturedAt = at
		}
	}
	return wm
}

// ExtractWindowMessages extracts inbound messages from tail transcript items that arrived
// strictly after the rollover Watermark, stripping any binary image bytes.
func ExtractWindowMessages(items []proto.Item, wm Watermark) []PendingMessage {
	seen := make(map[string]struct{})
	var out []PendingMessage
	for _, it := range items {
		if it.Role != "user" || prompts.DecisionDelivery(it) != nil {
			continue
		}
		afterSeq := wm.LastSeq > 0 && it.Seq > wm.LastSeq
		afterTime := (wm.LastSeq == 0 || it.Seq == 0) && !it.TS.IsZero() && it.TS.UTC().After(wm.CapturedAt.UTC())
		if !afterSeq && !afterTime {
			continue
		}
		var text string
		switch {
		case it.Kind == proto.KindImage || it.Image != nil:
			text = "[attachment omitted: picture]"
			if it.Image != nil && it.Image.Mime != "" {
				text = "[attachment omitted: " + it.Image.Mime + "]"
			}
		case it.Kind == proto.KindText:
			text = strings.TrimSpace(transcript.StripInlineMedia(it.Text))
		default:
			continue
		}
		if text == "" {
			continue
		}
		id := strings.TrimSpace(it.ID)
		if id == "" {
			id = fmt.Sprintf("seq:%d", it.Seq)
		}
		if _, covered := wm.SeenItemIDs[id]; covered {
			continue
		}
		if _, duplicate := seen[id]; duplicate {
			continue
		}
		seen[id] = struct{}{}
		at := it.TS.UTC()
		if at.IsZero() {
			at = wm.CapturedAt.UTC()
		}
		out = append(out, PendingMessage{
			ID:        id,
			Seq:       it.Seq,
			Kind:      "owner",
			Source:    "transcript_window",
			Text:      text,
			ArrivedAt: at,
		})
	}
	slices.SortStableFunc(out, func(a, b PendingMessage) int {
		if a.Seq > 0 && b.Seq > 0 && a.Seq != b.Seq {
			return cmp.Compare(a.Seq, b.Seq)
		}
		if !a.ArrivedAt.IsZero() && !b.ArrivedAt.IsZero() {
			return a.ArrivedAt.Compare(b.ArrivedAt)
		}
		return 0
	})
	return out
}
