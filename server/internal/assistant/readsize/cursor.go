package readsize

import (
	"fmt"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/readview"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// Query uses the canonical history sequence shared by all execution adapters.
type Query struct {
	Brief        bool           `json:"brief"`
	ReplyVersion string         `json:"reply_version"`
	Scope        readview.Scope `json:"-"`
	Turns        int            `json:"turns"`
	Since        *int           `json:"since_seq"`
	History      string         `json:"history"`
	Full         bool           `json:"full"`
	Mode         string         `json:"mode"`
	// Offset and MaxChars read a byte window of the whole transcript (Window): from Offset, or its newest part.
	Offset   *int `json:"offset"`
	MaxChars int  `json:"max_chars"`
}

// windowed reports whether q reads a byte window of the whole transcript.
func (q Query) windowed() bool { return q.Offset != nil || q.MaxChars != 0 }

func (q Query) Params(session string) (map[string]any, error) {
	if q.Mode != "" && q.Mode != textfmt.ModeDefault && q.Mode != textfmt.ModeFinalReply {
		return nil, fmt.Errorf("mode must be %q or %q, not %q", textfmt.ModeDefault, textfmt.ModeFinalReply, q.Mode)
	}
	if q.Offset != nil && *q.Offset < 0 || q.MaxChars < 0 {
		return nil, fmt.Errorf("offset and max_chars must be non-negative")
	}
	p := map[string]any{"session_id": session, "lazy_images": true}
	if q.Since == nil {
		p["turns"] = Turns(q.Turns)
		return p, nil
	}
	if *q.Since < 0 {
		return nil, fmt.Errorf("since_seq must be non-negative")
	}
	p["after_seq"] = *q.Since
	p["limit"] = 8
	return p, nil
}

// Page is the subset of the canonical history page needed by agent_read.
type Page struct {
	Items     []proto.Item `json:"items"`
	ToSeq     *int         `json:"to_seq"`
	History   string       `json:"history"`
	MoreAfter bool         `json:"more_after"`
	Partial   bool         `json:"partial"`
}

func (p Page) Render(q Query, head, observed string, link func(id string) string) string {
	var prefix string
	q.Full = q.Full || q.windowed()
	// Echoing a reply_version asks what changed about that reply: it reads the reply alone, unless another view is named.
	if !q.Full && (q.Brief || q.ReplyVersion != "" && q.Since == nil && q.Mode == "") {
		q.Mode = textfmt.ModeFinalReply
	}

	if p.ToSeq != nil && p.History != "" {
		history := func(seq int) string {
			if !q.Scope.Bound() {
				return p.History
			}
			// The position survives changes to presentation. Reply versions below are view-specific.
			return q.Scope.Sign("history", p.History, seq)
		}
		if q.Since != nil && (q.History != "" && q.History != history(*q.Since) && q.History != p.History || *p.ToSeq < *q.Since) {
			return "history_changed: call agent_read again without since_seq"
		}
		prefix = fmt.Sprintf("next_seq: %d\nhistory: %s\n", *p.ToSeq, history(*p.ToSeq))
		if p.MoreAfter {
			prefix += "more_after: true\n"
		}
		if q.Since != nil && !p.Partial && !p.MoreAfter && !q.Full && (q.History == "" || q.History == history(*q.Since)) && *p.ToSeq == *q.Since && len(p.Items) == 0 {
			return "unchanged: true\n" + prefix + observed
		}
	} else if q.Since != nil {
		prefix = "cursor_unavailable: true\n"
	}
	if p.Partial {
		prefix = fmt.Sprintf("partial: true\nhistory: %s\n", p.History)
	}
	if q.Since == nil && q.Mode == textfmt.ModeFinalReply && q.Scope.Bound() && !q.Full && !p.Partial && !p.MoreAfter && p.History != "" {
		blocks, _ := Blocks(p.Items, q.Mode, true, link)
		version := q.Scope.Sign("reply", p.History, Turns(q.Turns), blocks)
		if len(blocks) > 0 && version != "" {
			prefix += "reply_version: " + version + "\n"
			if q.ReplyVersion == version {
				return "unchanged: true\n" + prefix + head + "\n" + observed
			}
		}
	}
	if q.ReplyVersion != "" {
		prefix += "refresh: reply or read scope changed, incomplete page or full read\n"
	}
	if q.windowed() {
		blocks, _ := Blocks(p.Items, q.Mode, true, link)
		return prefix + Window(head, blocks, q.Offset, q.MaxChars) + observed
	}
	if q.Since == nil {
		return prefix + TranscriptWithOptions(head, p.Items, Options{Turns: q.Turns, Full: q.Full, Mode: q.Mode}, link) + observed
	}
	blocks, cut := Blocks(p.Items, q.Mode, q.Full, link)
	if !q.Full {
		return prefix + Preview(head, prefix, blocks, cut) + observed
	}
	return prefix + textfmt.JoinTranscript(head, blocks) + observed
}
