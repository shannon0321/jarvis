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
	return Options{Turns: q.Turns, Full: q.Full, Mode: q.Mode, IncludeToolOutput: q.IncludeToolOutput}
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

// renderBudget returns the target rendered body byte budget for incremental page accumulation.
func (q Query) renderBudget(headLen int) int {
	if q.Full {
		if q.MaxChars > 0 && q.MaxChars < textfmt.TranscriptMaxBytes {
			return q.MaxChars
		}
		return textfmt.TranscriptMaxBytes - headLen - 256
	}
	return max(TranscriptPreview-headLen-2*NoticeMax-256, 256)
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
	FromSeq   *int         `json:"from_seq,omitempty"`
	ToSeq     *int         `json:"to_seq"`
	History   string       `json:"history"`
	MoreAfter bool         `json:"more_after"`
	Partial   bool         `json:"partial"`
}

// LoadPage decodes only the fields used by the final reply view. Preserve
// positions, including non-text items, for native message boundaries and
// the distinction between an empty page and a page with no visible reply.
func (q Query) LoadPage(read func(any) error) (Page, error) {
	if q.effective().Mode != textfmt.ModeFinalReply {
		var p Page
		err := read(&p)
		return p, err
	}
	var reply struct {
		Page
		Items []struct {
			ID        string `json:"id"`
			Seq       int    `json:"seq"`
			Role      string `json:"role"`
			Kind      string `json:"kind"`
			Text      string `json:"text"`
			Narration bool   `json:"narration"`
			FullSize  int    `json:"full_size"`
		} `json:"items"`
	}
	if err := read(&reply); err != nil {
		return Page{}, err
	}
	p := reply.Page
	p.Items = make([]proto.Item, len(reply.Items))
	for i, it := range reply.Items {
		p.Items[i] = proto.Item{ID: it.ID, Seq: it.Seq, Role: it.Role, Kind: it.Kind, Text: it.Text, Narration: it.Narration, FullSize: it.FullSize}
	}
	return p, nil
}

func (p Page) Render(q Query, head, observed string, link func(id string) string) string {
	return p.RenderPages(q, head, observed, link, nil)
}

// RenderPages advances a cursor only over complete pages that fit the selected view.
func (p Page) RenderPages(q Query, head, observed string, link func(string) string, next func(int) (Page, error)) string {
	q = q.effective()
	if p.ToSeq != nil && !q.MatchesHistory(p.History, *p.ToSeq) {
		if p.History != "" {
			return "history_changed: call agent_read again without since_seq"
		}
		next = nil
	}
	var blocks []string
	var cut int
	if q.Since != nil {
		p, blocks, cut = p.incremental(q, len(head), link, next)
	}
	var prefix string
	if p.ToSeq != nil && p.History != "" {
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
		reply, sourceCuts := textfmt.TranscriptFinalReplyBlocks(p.Items, link, 0)
		var truncated bool
		if q.Full {
			whole, truncated = textfmt.JoinTranscriptWithCut(head, reply)
		}
		if len(reply) > 0 && sourceCuts == 0 && !truncated {
			version := q.Scope.Sign("reply", p.History, Turns(q.Turns), reply)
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
	reserve := prefix
	if q.Since == nil {
		var formatter textfmt.TranscriptFormatter
		blocks, cut = q.options().blocks(&formatter, p.Items, link)
		reserve = ""
	}
	if q.windowed() {
		return prefix + Window(head, blocks, q.Offset, q.MaxChars) + observed
	}
	if q.Full {
		return prefix + textfmt.JoinTranscript(head, blocks) + observed
	}
	return prefix + Preview(head, reserve, blocks, cut) + observed
}

// resumeAfter keeps only the unread suffix of a continuation. The span covers
// lines without items too. Older sources omit from_seq and honor after_seq.
func (p *Page) resumeAfter(covered int) bool {
	if p.FromSeq == nil || *p.FromSeq == covered {
		return true
	}
	if *p.FromSeq > covered {
		return false
	}
	for len(p.Items) > 0 && p.Items[0].Seq <= covered {
		p.Items = p.Items[1:]
	}
	return true
}

// incremental formats each page once. Keep the last accepted cursor when a
// speculative page fails, changes generation, stalls or exceeds the budget.
func (p Page) incremental(q Query, headLen int, link func(string) string, next func(int) (Page, error)) (Page, []string, int) {
	if !p.resumeAfter(*q.Since) {
		return Page{Partial: true, History: q.SignedHistory(p.History, *q.Since)}, nil, 0
	}
	var formatter textfmt.TranscriptFormatter
	opts := q.options()
	blocks, cut := opts.blocks(&formatter, p.Items, link)
	if next == nil || !p.MoreAfter || p.Partial || p.ToSeq == nil || *p.ToSeq <= *q.Since {
		return p, blocks, cut
	}
	budget, size := q.renderBudget(headLen), blockBytes(blocks)
	for steps := 1; steps < MaxSinceSeqPages && p.MoreAfter && (len(blocks) == 0 || size < budget); steps++ {
		covered := *p.ToSeq
		page, err := next(covered)
		if err != nil || page.Partial || page.History != p.History || page.ToSeq == nil || *page.ToSeq <= covered {
			break
		}
		if !page.resumeAfter(covered) {
			break
		}
		more, cuts := opts.blocks(&formatter, page.Items, link)
		// Pages contain whole native sequences. The final reply view
		// keeps its last answer across pages containing only work.
		total := blockBytes(more)
		if opts.Mode != textfmt.ModeFinalReply || len(more) == 0 {
			total += size
			more, cuts = append(blocks, more...), cut+cuts
		}
		if len(blocks) > 0 && total > budget {
			break
		}
		p, blocks, cut, size = page, more, cuts, total
	}
	return p, blocks, cut
}

func blockBytes(blocks []string) int {
	n := 0
	for _, block := range blocks {
		n += len(block)
	}
	return n
}
