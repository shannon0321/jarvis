package gates

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/url"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ReplyMax is the most of an answer's body a gate proxy copies to read the message id from; an answer longer than that
// (or, compressed, longer once read) is not read and the write is told with no id.
const ReplyMax = 256 << 10

// QueryKey binds a grant to the confirmed query's semantics. Distinct keys may be reordered, and equivalent escaping
// may differ; values of a repeated key keep their order, which an API may treat as significant. If either query is
// malformed, only the same raw bytes match: ParseQuery can return a partial map together with an error.
func QueryKey(raw string) string {
	q, err := url.ParseQuery(raw)
	if err != nil {
		return "raw\x00" + raw
	}
	return "parsed\x00" + q.Encode()
}

// ReplyCopy is the start of an answer's body, as it went to the command: at most ReplyMax bytes, and whether there
// was more. Nothing is kept until Start, which a proxy calls only for a 2xx JSON answer to a write.
type ReplyCopy struct {
	on       bool
	encoding string // the answer's Content-Encoding
	buf      []byte
	over     bool
}

// Start begins copying an answer whose Content-Encoding is encoding.
func (r *ReplyCopy) Start(encoding string) { r.on, r.encoding = true, encoding }

// Add copies b, what the command got, while there is room.
func (r *ReplyCopy) Add(b []byte) {
	if r == nil || !r.on || len(b) == 0 {
		return
	}
	room := ReplyMax - len(r.buf)
	if len(b) > room {
		b, r.over = b[:max(room, 0)], true
	}
	r.buf = append(r.buf, b...)
}

// MessageRef is the id of the message the API's answer says the write made: the first non-empty string among
// data.message_id, data.messageId, message_id and messageId (a gateway's receipt names it one way, the Open Platform's
// answer another), as the API wrote it (proto.CleanMessageRef: one longer than proto.MessageRefMost characters is none,
// never a cut one). It is empty when the answer has none, is not JSON, was longer than ReplyMax (compressed or not),
// or is compressed in a way other than gzip: the write is told all the same, only without an id. The copy is dropped once
// it is read.
func (r *ReplyCopy) MessageRef() string {
	if r == nil {
		return ""
	}
	body := r.buf
	r.buf = nil
	if !r.on || r.over || len(body) == 0 {
		return ""
	}
	switch r.encoding {
	case "", "identity":
	case "gzip", "x-gzip":
		var ok bool
		if body, ok = GunzipCapped(body, ReplyMax); !ok {
			return ""
		}
	default:
		return ""
	}
	var answer map[string]any
	if json.Unmarshal(body, &answer) != nil {
		return ""
	}
	data, _ := answer["data"].(map[string]any)
	for _, from := range []map[string]any{data, answer} {
		for _, key := range []string{"message_id", "messageId"} {
			if id, _ := from[key].(string); strings.TrimSpace(id) != "" {
				return proto.CleanMessageRef(id)
			}
		}
	}
	return ""
}

// GunzipCapped is b gunzipped, which may be at most most bytes; false when it is not gzip or has more. It reads most+1
// bytes at the most, so a small stream that inflates to gigabytes costs no more than an answer of most bytes.
func GunzipCapped(b []byte, most int) ([]byte, bool) {
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, false
	}
	return ReadCapped(zr, most)
}

// ReadCapped is all of r, which may be at most most bytes; false when it has more or fails. It reads most+1 bytes at
// the most.
func ReadCapped(r io.Reader, most int) ([]byte, bool) {
	body, err := io.ReadAll(io.LimitReader(r, int64(most)+1))
	if err != nil || len(body) > most {
		return nil, false
	}
	return body, true
}
