package conversationlog

import (
	"encoding/json/jsontext"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// RelayPage is the open runtime envelope. Preserve fields from newer peers
// while the current reader projects the item coordinates and measurements.
type RelayPage struct {
	SessionID   string         `json:"session_id,omitempty"`
	History     string         `json:"history,omitempty"`
	Items       []RelayItem    `json:"items"`
	FromSeq     *int           `json:"from_seq,omitempty"`
	ToSeq       *int           `json:"to_seq,omitempty"`
	More        *bool          `json:"more,omitempty"`
	FoldedRange *bool          `json:"folded_range,omitempty"`
	Extra       jsontext.Value `json:",embed"`
}

type RelayItem struct {
	proto.Item
	Extra jsontext.Value `json:",embed"`
}

// Values gives transforms their own item slice. Nested payloads remain immutable.
func (p *RelayPage) Values() []proto.Item {
	items := make([]proto.Item, len(p.Items))
	for i := range p.Items {
		items[i] = p.Items[i].Item
	}
	return items
}

// SetItems keeps unknown fields on surviving IDs only. A fold can replace
// several items with one newly generated summary.
func (p *RelayPage) SetItems(items []proto.Item) {
	if slices.EqualFunc(p.Items, items, func(previous RelayItem, next proto.Item) bool { return previous.ID == next.ID }) {
		for i := range items {
			p.Items[i].Item = items[i]
		}
		return
	}
	extras := map[string]jsontext.Value{}
	for i := range p.Items {
		row := &p.Items[i]
		if len(row.Extra) > 0 && row.ID != "" {
			extras[row.ID] = row.Extra
		}
	}
	p.Items = p.Items[:0]
	for i := range items {
		p.Items = append(p.Items, RelayItem{Item: items[i], Extra: extras[items[i].ID]})
	}
}
