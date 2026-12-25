package usagewindows

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// CodexSample is one token_count event's rate_limits.
type CodexSample struct {
	At      time.Time
	Plan    string
	Windows []proto.UsageWindow
}

// LastCodexSample returns the newest token_count rate_limits found in the tail of a rollout file.
func LastCodexSample(path string, tailBytes int64) (CodexSample, bool) {
	f, err := os.Open(path)
	if err != nil {
		return CodexSample{}, false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() == 0 {
		return CodexSample{}, false
	}
	off := int64(0)
	if st.Size() > tailBytes {
		off = st.Size() - tailBytes
	}
	buf := make([]byte, st.Size()-off)
	got, err := f.ReadAt(buf, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return CodexSample{}, false
	}
	buf = buf[:got]
	if off > 0 { // the first line of the tail is cut
		i := bytes.IndexByte(buf, '\n')
		if i < 0 {
			return CodexSample{}, false
		}
		buf = buf[i+1:]
	}
	for end := len(buf); end > 0; {
		start := bytes.LastIndexByte(buf[:end], '\n') + 1
		if s, ok := ParseCodexRateLimits(buf[start:end]); ok {
			return s, true
		}
		end = start - 1
	}
	return CodexSample{}, false
}

type codexLimitWindow struct {
	UsedPercent   *float64 `json:"used_percent"`
	WindowMinutes *int     `json:"window_minutes"`
	ResetsAt      *int64   `json:"resets_at"`
}

// ParseCodexRateLimits reads one rollout line; ok only for a token_count event of Codex's own limit
// that carries at least one window with a positive length.
func ParseCodexRateLimits(line []byte) (CodexSample, bool) {
	if !bytes.Contains(line, []byte(`"rate_limits"`)) {
		return CodexSample{}, false
	}
	var l struct {
		Timestamp string `json:"timestamp"`
		Payload   struct {
			Type       string `json:"type"`
			RateLimits *struct {
				LimitID   *string           `json:"limit_id"`
				PlanType  *string           `json:"plan_type"`
				Primary   *codexLimitWindow `json:"primary"`
				Secondary *codexLimitWindow `json:"secondary"`
			} `json:"rate_limits"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &l) != nil || l.Payload.Type != "token_count" || l.Payload.RateLimits == nil {
		return CodexSample{}, false
	}
	rl := l.Payload.RateLimits
	if rl.LimitID != nil && *rl.LimitID != "" && *rl.LimitID != "codex" { // a model's own limit ("premium")
		return CodexSample{}, false
	}
	at, err := time.Parse(time.RFC3339Nano, l.Timestamp)
	if err != nil {
		return CodexSample{}, false
	}
	s := CodexSample{At: at}
	if rl.PlanType != nil {
		s.Plan = strings.ToLower(strings.TrimSpace(*rl.PlanType))
	}
	for _, w := range []*codexLimitWindow{rl.Primary, rl.Secondary} {
		if w != nil {
			s.Windows = appendCodexWindow(s.Windows, w.UsedPercent, w.WindowMinutes, w.ResetsAt)
		}
	}
	return s, len(s.Windows) > 0
}

func appendCodexWindow(windows []proto.UsageWindow, usedPercent *float64, minutes *int, resetsAt *int64) []proto.UsageWindow {
	if usedPercent == nil || minutes == nil || *minutes <= 0 {
		return windows
	}
	win := proto.UsageWindow{Label: proto.WindowLabel(*minutes), WindowMinutes: *minutes, UsedPercent: ClampPercent(*usedPercent)}
	if resetsAt != nil && *resetsAt > 0 {
		t := time.Unix(*resetsAt, 0).UTC()
		win.ResetsAt = &t
	}
	return append(windows, win)
}
