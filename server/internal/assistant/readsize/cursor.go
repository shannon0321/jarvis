package readsize

import (
	"fmt"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/readview"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

const (
	// SinceSeqPageLimit is how many raw canonical items each incremental since_seq page scans, large enough to avoid
	// returning empty pages on tool-heavy stretches without overflowing TranscriptPreview.
	SinceSeqPageLimit = 40
	// MaxSinceSeqPages bounds how many consecutive raw pages an incremental read scans to gather renderable blocks.
	MaxSinceSeqPages = 10
)

// Query uses the canonical history sequence shared by all execution adapters.
type Query struct {
	Brief             bool           `json:"brief"`
	ReplyVersion      string         `json:"reply_version"`
	Scope             readview.Scope `json:"-"`
	Turns             int            `json:"turns"`
	Since             *int           `json:"since_seq"`
	History           string         `json:"history"`
	Full              bool           `json:"full"`
	Mode              string         `json:"mode"`
	IncludeToolOutput bool           `json:"include_tool_output"`
	// Offset and MaxChars read a byte window of the whole transcript (Window): from Offset, or its newest part.
	Offset   *int `json:"offset"`
	MaxChars int  `json:"max_chars"`
}

// windowed reports whether q reads a byte window of the whole transcript.
func (q Query) windowed() bool { return q.Offset != nil || q.MaxChars != 0 }

func (q Query) effective() Query {
	q.Full = q.Full || q.windowed()
	// brief reads the last reply alone, whole with full. Echoing a reply_version asks what changed about that reply: it
	// reads the reply alone too, unless another view is named.
	if q.Brief && (!q.Full || q.Mode == "") || !q.Full && q.ReplyVersion != "" && q.Since == nil && q.Mode == "" {
		q.Mode = textfmt.ModeFinalReply
	}
	return q
}

func (q Query) options() Options {
	eff := q.effective()
	return Options{Turns: eff.Turns, Full: eff.Full, Mode: eff.Mode, IncludeToolOutput: eff.IncludeToolOutput}
}

// SignedHistory returns the scope-bound history token for (rawHistory, seq).
func (q Query) SignedHistory(rawHistory string, seq int) string {
	if !q.Scope.Bound() {
		return rawHistory
	}
	// The position survives changes to presentation. Reply versions below are view-specific.
	return q.Scope.Sign("history", rawHistory, seq)
}

// MatchesHistory reports whether an incremental read's requested cursor still aligns with rawHistory and toSeq.
func (q Query) MatchesHistory(rawHistory string, toSeq int) bool {
	if q.Since == nil {
		return true
	}
	if toSeq < *q.Since {
		return false
	}
	return q.History == "" || q.History == q.SignedHistory(rawHistory, *q.Since) || q.History == rawHistory
}

// RenderBudget returns the target rendered body byte budget for incremental page accumulation.
func (q Query) RenderBudget(headLen int) int {
	eff := q.effective()
	if eff.Full {
		if eff.MaxChars > 0 && eff.MaxChars < textfmt.TranscriptMaxBytes {
			return eff.MaxChars
		}
		return textfmt.TranscriptMaxBytes - headLen - 256
	}
	return max(TranscriptPreview-headLen-2*NoticeMax-256, 256)
}

// RenderedSize returns how many non-empty transcript blocks and total bytes items render to under q.
func (q Query) RenderedSize(items []proto.Item, link func(id string) string) (blocks, bytes int) {
	rendered, _ := BlocksWithOptions(items, q.options(), link)
	for _, b := range rendered {
		bytes += len(b)
	}
	return len(rendered), bytes
}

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
	p["limit"] = SinceSeqPageLimit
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
	q = q.effective()

	if p.ToSeq != nil && p.History != "" {
		if q.Since != nil && !q.MatchesHistory(p.History, *p.ToSeq) {
			return "history_changed: call agent_read again without since_seq"
		}
		prefix = fmt.Sprintf("next_seq: %d\nhistory: %s\n", *p.ToSeq, q.SignedHistory(p.History, *p.ToSeq))
		if p.MoreAfter {
			prefix += "more_after: true\n"
		}
		if q.Since != nil && !p.Partial && !p.MoreAfter && !q.Full && (q.History == "" || q.History == q.SignedHistory(p.History, *q.Since)) && *p.ToSeq == *q.Since && len(p.Items) == 0 {
			return "unchanged: true\n" + prefix + observed
		}
	} else if q.Since != nil {
		prefix = "cursor_unavailable: true\n"
	}
	if p.Partial {
		prefix = fmt.Sprintf("partial: true\nhistory: %s\n", p.History)
	}
	var whole string
	if q.Since == nil && q.Mode == textfmt.ModeFinalReply && q.Scope.Bound() && !q.windowed() && !p.Partial && !p.MoreAfter && p.History != "" {
		blocks, sourceCuts := BlocksWithOptions(p.Items, Options{Mode: q.Mode, Full: true, IncludeToolOutput: q.IncludeToolOutput}, link)
		var cut bool
		if q.Full {
			whole, cut = textfmt.JoinTranscriptWithCut(head, blocks)
		}
		if len(blocks) > 0 && sourceCuts == 0 && !cut {
			version := q.Scope.Sign("reply", p.History, Turns(q.Turns), blocks)
			prefix += "reply_version: " + version + "\n"
			if !q.Full && q.ReplyVersion == version {
				return "unchanged: true\n" + prefix + head + "\n" + observed
			}
		}
	}
	if q.ReplyVersion != "" {
		prefix += "refresh: reply or read scope changed, incomplete page or full read\n"
	}
	if whole != "" {
		return prefix + whole + observed
	}
	if q.windowed() {
		blocks, _ := BlocksWithOptions(p.Items, Options{Mode: q.Mode, Full: true, IncludeToolOutput: q.IncludeToolOutput}, link)
		return prefix + Window(head, blocks, q.Offset, q.MaxChars) + observed
	}
	opts := q.options()
	if q.Since == nil {
		return prefix + TranscriptWithOptions(head, p.Items, opts, link) + observed
	}
	blocks, cut := BlocksWithOptions(p.Items, opts, link)
	if !q.Full {
		return prefix + Preview(head, prefix, blocks, cut) + observed
	}
	return prefix + textfmt.JoinTranscript(head, blocks) + observed
}
