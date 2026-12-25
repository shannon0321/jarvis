// Package itemframes bounds item delivery by encoded bytes and transcript sequence groups.
package itemframes

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"maps"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	FrameLimit = 64 << 10
	PageLimit  = 256 << 10
)

func Encoder(w io.Writer) *json.Encoder {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc
}

func Marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	if err := Encoder(&b).Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

// Fragment carries JSON bytes. A reader applies the decoded page or upsert only after every part is present.
type Fragment struct {
	Digest string `json:"digest"`
	Index  int    `json:"index"`
	Total  int    `json:"total"`
	Data   []byte `json:"data"`
}

type PageFragment struct {
	Part Fragment `json:"item_fragment"`
}

func FragmentSize(limit int) int { return (limit - 1024) / 4 * 3 }

func Part(data []byte, digest string, index, size int) (Fragment, bool) {
	total := (len(data) + size - 1) / size
	if index < 0 || index >= total {
		return Fragment{}, false
	}
	start := index * size
	return Fragment{Digest: digest, Index: index, Total: total, Data: data[start:min(start+size, len(data))]}, true
}

func Digest(data []byte) string {
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:])
}

type FragmentFrame struct {
	Type      string   `json:"type"`
	MachineID string   `json:"machine_id"`
	SessionID string   `json:"session_id"`
	Part      Fragment `json:"item_fragment"`
}

// EncodedItems holds the native row order and the bytes of its complete sequence groups.
type EncodedItems struct {
	body   []byte
	groups []itemGroup
}

type itemGroup struct {
	seq        int
	start, end int
}

// EncodeItems encodes each item once for the journal and any socket whose projection uses these rows.
func EncodeItems(items []proto.Item) (EncodedItems, error) {
	if items == nil {
		return EncodedItems{body: []byte("null")}, nil
	}
	estimated := 2
	for i := range items {
		it := &items[i]
		estimated += len(it.Text) + len(it.ToolInput) + 128
	}
	var body bytes.Buffer
	body.Grow(estimated)
	enc := Encoder(&body)
	groups := make([]itemGroup, 0, len(items))
	body.WriteByte('[')
	for i := range items {
		if i > 0 {
			body.WriteByte(',')
		}
		start := body.Len()
		if err := enc.Encode(&items[i]); err != nil {
			return EncodedItems{}, err
		}
		body.Truncate(body.Len() - 1) // Encoder terminates each record with a newline.
		seq := items[i].Seq
		if n := len(groups); n > 0 && groups[n-1].seq == seq {
			groups[n-1].end = body.Len()
		} else {
			groups = append(groups, itemGroup{seq, start, body.Len()})
		}
	}
	body.WriteByte(']')
	return EncodedItems{body: body.Bytes(), groups: groups}, nil
}

// Page attaches the encoded rows to the journal's metadata without encoding them again.
func (e EncodedItems) Page(page Page) ([]byte, error) {
	return Marshal(struct {
		Items json.RawMessage `json:"items"`
		Page
	}{e.body, page})
}

// Frames advances coverage over complete sequence groups. An authoritative newest replay is one
// logical page, while a continuation may commit each group as soon as all of its blocks are present.
func Frames(machineID, sessionID string, out map[string]any) [][]byte {
	if items, ok := out["items"].([]proto.Item); ok {
		encoded, err := EncodeItems(items)
		if err != nil {
			return nil
		}
		return encoded.Frames(machineID, sessionID, out)
	}
	raw, err := Marshal(out)
	if err != nil {
		return nil
	}
	if len(raw) <= FrameLimit {
		return [][]byte{raw}
	}
	return fragmentFrames(machineID, sessionID, raw)
}

// Frames attaches an envelope to these rows. The entire envelope fits on a single frame or is split
// at complete sequence groups, with fragments for any group that needs more room.
func (e EncodedItems) Frames(machineID, sessionID string, out map[string]any) [][]byte {
	event := maps.Clone(out)
	event["items"] = json.RawMessage(e.body)
	from, fromOK := out["from_seq"].(int)
	to, toOK := out["to_seq"].(int)
	_, snapshot := out["has_more"]
	split := !snapshot && fromOK && toOK && len(e.groups) > 1
	if !split || len(e.body) <= FrameLimit {
		raw, err := Marshal(event)
		if err != nil {
			return nil
		}
		if len(raw) <= FrameLimit {
			return [][]byte{raw}
		}
		if !split {
			return fragmentFrames(machineID, sessionID, raw)
		}
	}
	event["items"] = []proto.Item{}
	header, err := Marshal(event)
	if err != nil {
		return nil
	}
	// An old-sequence mutation must be delivered without claiming coverage over unreceived source lines.
	groups := e.groups
	compare := func(a, b itemGroup) int { return cmp.Compare(a.seq, b.seq) }
	if !slices.IsSortedFunc(groups, compare) {
		groups = slices.Clone(groups)
		slices.SortStableFunc(groups, compare)
	}
	var frames [][]byte
	emit := func(batch []itemGroup, size int, last bool) bool {
		next := to
		frame := maps.Clone(event)
		if !last {
			next = max(from, min(to, batch[len(batch)-1].seq))
			delete(frame, "item_cursor")
			delete(frame, "more_after")
		}
		frame["from_seq"], frame["to_seq"] = from, next
		rows := make(json.RawMessage, 1, size)
		rows[0] = '['
		for i, group := range batch {
			if i > 0 {
				rows = append(rows, ',')
			}
			rows = append(rows, e.body[group.start:group.end]...)
		}
		frame["items"] = append(rows, ']')
		body, err := Marshal(frame)
		if err != nil {
			return false
		}
		if len(body) <= FrameLimit {
			frames = append(frames, body)
		} else {
			parts := fragmentFrames(machineID, sessionID, body)
			if len(parts) == 0 {
				return false
			}
			frames = append(frames, parts...)
		}
		from = next
		return true
	}
	overhead := len(header) + 64 // space for intermediate sequence numbers and list punctuation
	used, size, start := overhead, 2, 0
	for lo := 0; lo < len(groups); {
		hi := lo + 1
		groupSize := groups[lo].end - groups[lo].start + 2
		for hi < len(groups) && groups[hi].seq == groups[lo].seq {
			groupSize += 1 + groups[hi].end - groups[hi].start
			hi++
		}
		if lo > start && used+groupSize > FrameLimit {
			if !emit(groups[start:lo], size, false) {
				return nil
			}
			start, used, size = lo, overhead, 2
		}
		used += groupSize
		size += groupSize - 2
		if lo > start {
			size++
		}
		lo = hi
	}
	if !emit(groups[start:], size, true) {
		return nil
	}
	return frames
}

func FragmentEnvelope(machineID, sessionID string, part Fragment) FragmentFrame {
	return FragmentFrame{Type: "item_fragment", MachineID: machineID, SessionID: sessionID, Part: part}
}

func fragmentFrames(machineID, sessionID string, raw []byte) [][]byte {
	digest := Digest(raw)
	overhead, _ := json.Marshal(FragmentEnvelope(machineID, sessionID, Fragment{Digest: digest}))
	size := FragmentSize(FrameLimit - len(overhead))
	if size <= 0 {
		return nil
	}
	var frames [][]byte
	for i := 0; ; i++ {
		part, ok := Part(raw, digest, i, size)
		if !ok {
			return frames
		}
		body, err := json.Marshal(FragmentEnvelope(machineID, sessionID, part))
		if err != nil || len(body) > FrameLimit {
			return nil
		}
		frames = append(frames, body)
	}
}

func ResetEvent(address [2]string) map[string]any {
	return map[string]any{
		"type": "items", "machine_id": address[0], "session_id": address[1],
		"items": []proto.Item{}, "item_reset": true,
	}
}

func UpdateEvent(address [2]string, page Page, token string) map[string]any {
	event := page.Span.Into(map[string]any{
		"type": "items", "machine_id": address[0], "session_id": address[1],
		"items": page.Items,
	})
	if page.Partial {
		event["partial"] = true
	} else if token != "" {
		event["item_cursor"] = token
	}
	if page.MoreAfter {
		event["more_after"] = true
	}
	return event
}
