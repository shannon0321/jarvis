package assistantrt

import (
	"bufio"
	"encoding/json"
	"io"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	handoffSummaryMax = 12000 // characters of the compaction summary
	handoffTurnMax    = 800   // characters of each recent message
	handoffRecentMax  = 6000  // characters of the recent messages together
	handoffTurns      = 12
	HandoffPageLimit  = 400
)

// HandoffTurn is one recent message of a conversation handed off: role user or assistant.
type HandoffTurn struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

// Handoff is what assistant.handoff reads from a conversation: its latest compaction summary ("" when it was never
// compacted) and the messages after it, the newest last.
type Handoff struct {
	Summary string        `json:"summary"`
	Recent  []HandoffTurn `json:"recent"`
}

// ProjectHandoff bounds the summary and recent turns sent when a conversation moves on.
func ProjectHandoff(summary string, items []proto.Item, after int) Handoff {
	return Handoff{Summary: clipHandoff(summary, handoffSummaryMax), Recent: recentTurns(items, after)}
}

// LastCompactSummary is the summary of a transcript's last compaction (Claude Code's JSONL or a Codex rollout) and
// its line (1-based; 0 when it was never compacted).
func LastCompactSummary(r io.Reader) (summary string, at int) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 64*1024*1024)
	for seq := 1; sc.Scan(); seq++ {
		if s, ok := compactSummary(sc.Bytes()); ok {
			summary, at = s, seq
		}
	}
	return summary, at
}

// anyContextRe is every block Persona put before a message (the snapshot, an earlier handoff, a relay's note).
var anyContextRe = lazyre.New(`(?s)<` + compat.ContextPattern() + `[^>]*>.*?</` + compat.ContextPattern() + `>\s*`)

// recentTurns are the text of the user's and the assistant's messages after line `after`, the newest last, within
// handoffTurns messages and handoffRecentMax characters.
func recentTurns(items []proto.Item, after int) []HandoffTurn {
	out := []HandoffTurn{}
	for _, it := range items {
		if it.Seq <= after || it.Kind != proto.KindText || (it.Role != "user" && it.Role != "assistant") {
			continue
		}
		text := strings.TrimSpace(anyContextRe.ReplaceAllString(it.Text, ""))
		if text == "" {
			continue
		}
		out = append(out, HandoffTurn{Role: it.Role, Text: clipHandoff(text, handoffTurnMax)})
	}
	if len(out) > handoffTurns {
		out = out[len(out)-handoffTurns:]
	}
	total := 0
	for i := len(out) - 1; i >= 0; i-- { // the newest are kept
		total += len([]rune(out[i].Text))
		if total > handoffRecentMax {
			return out[i+1:]
		}
	}
	return out
}

// compactSummary is the summary a transcript line carries: Claude Code's user line with isCompactSummary, or a
// Codex rollout's compacted line.
func compactSummary(line []byte) (string, bool) {
	var e struct {
		Type             string `json:"type"`
		IsCompactSummary bool   `json:"isCompactSummary"`
		Message          *struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
		Payload struct {
			Message string `json:"message"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &e) != nil {
		return "", false
	}
	switch {
	case e.Type == "user" && e.IsCompactSummary && e.Message != nil:
		var s string
		if json.Unmarshal(e.Message.Content, &s) == nil {
			return strings.TrimSpace(s), true
		}
		var blocks []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		_ = json.Unmarshal(e.Message.Content, &blocks)
		var b strings.Builder
		for _, bl := range blocks {
			if bl.Type == "text" {
				b.WriteString(bl.Text)
			}
		}
		return strings.TrimSpace(b.String()), true
	case e.Type == "compacted" && strings.TrimSpace(e.Payload.Message) != "":
		return strings.TrimSpace(e.Payload.Message), true
	}
	return "", false
}

func clipHandoff(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}
