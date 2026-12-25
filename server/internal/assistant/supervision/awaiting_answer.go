package supervision

import (
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// AwaitingAnswerGrace bounds how long a settled supervised turn whose transcript ends mid-tool-chain
// may stay silent before supervision treats it as an interrupted stop and wakes the supervisor.
const AwaitingAnswerGrace = 15 * time.Second

func noticeCode(it proto.Item) string {
	if it.Facets != nil && it.Facets.Notice != nil {
		return it.Facets.Notice.Code
	}
	return ""
}

func isTerminalErrorNotice(code string) bool {
	switch code {
	case proto.NoticeCodeAPIError, proto.NoticeCodeInterrupted, proto.NoticeCodeRuntimeError, proto.NoticeCodeUsageLimit:
		return true
	}
	return false
}

// AwaitingAnswer reports whether items end mid-tool-chain without a turn-duration close,
// terminal error notice, or final assistant reply.
func AwaitingAnswer(items []proto.Item) bool {
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		switch it.Kind {
		case proto.KindTurnDuration:
			return false
		case proto.KindNotice:
			if isTerminalErrorNotice(noticeCode(it)) {
				return false
			}
		case proto.KindText:
			return it.Role != "assistant"
		case proto.KindToolUse, proto.KindToolResult, proto.KindThinking:
			return true
		}
	}
	return false
}

// TurnErrorNotice returns a trailing terminal error notice text when a turn ended with an error
// notice and no subsequent assistant reply or turn-duration marker.
func TurnErrorNotice(items []proto.Item) string {
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		switch it.Kind {
		case proto.KindTurnDuration, proto.KindToolUse, proto.KindToolResult, proto.KindThinking:
			return ""
		case proto.KindText:
			if it.Role == "assistant" {
				return ""
			}
		case proto.KindNotice:
			if code := noticeCode(it); isTerminalErrorNotice(code) {
				if text := strings.TrimSpace(it.Text); text != "" {
					return text
				}
				return code
			}
		}
	}
	return ""
}

// AwaitingKey identifies a worker session held in the awaiting-answer grace window.
type AwaitingKey struct {
	MachineID string
	SessionID string
}

type awaitingEntry struct {
	stretch time.Time
	since   time.Time
	timer   *time.Timer
}

// AwaitingBook tracks bounded awaiting-answer grace holds per worker session and work stretch.
type AwaitingBook struct {
	mu    sync.Mutex
	holds map[AwaitingKey]*awaitingEntry
}

// Hold checks or starts a bounded grace window for key on stretch. It returns true once the grace
// window has elapsed for this stretch (clearing the hold); otherwise it arms onExpire once and
// returns false.
func (b *AwaitingBook) Hold(key AwaitingKey, stretch, now time.Time, grace time.Duration, onExpire func()) bool {
	if grace <= 0 {
		grace = AwaitingAnswerGrace
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.holds == nil {
		b.holds = make(map[AwaitingKey]*awaitingEntry)
	}
	if e := b.holds[key]; e != nil && e.stretch.Equal(stretch) {
		if !now.Before(e.since.Add(grace)) {
			if e.timer != nil {
				e.timer.Stop()
			}
			delete(b.holds, key)
			return true
		}
		return false
	} else if e != nil && e.timer != nil {
		e.timer.Stop()
	}
	entry := &awaitingEntry{stretch: stretch, since: now}
	if onExpire != nil {
		entry.timer = time.AfterFunc(grace, onExpire)
	}
	b.holds[key] = entry
	return false
}

// Clear cancels and removes any pending awaiting-answer grace hold for key.
func (b *AwaitingBook) Clear(key AwaitingKey) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if e := b.holds[key]; e != nil {
		if e.timer != nil {
			e.timer.Stop()
		}
		delete(b.holds, key)
	}
}
