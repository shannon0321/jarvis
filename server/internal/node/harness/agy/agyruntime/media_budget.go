package agyruntime

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A conversation's requests carry every picture since it was last compacted, and the provider refuses a request whose inline
// media exceed its budget ("request inline media budget exceeded (25165824)"): from then on every turn fails the same
// way. The pictures already in a conversation are counted from its projection (agy.Projection sets each picture's
// Size), and crossing a share of the budget puts one notice ahead of the conversation's next input, once per share until
// it is compacted.
const (
	// DefaultMediaBudget is the provider's limit as its refusal states it.
	DefaultMediaBudget = 25165824
	// EnvMediaBudget overrides the budget in bytes.
	EnvMediaBudget = "PERSONA_AGY_MEDIA_BUDGET"
	// mediaWarnPercent: the worker is told to stop reading raw pictures. mediaHardPercent: it is told to hand over.
	mediaWarnPercent = 50
	mediaHardPercent = 80
)

// Media notice levels recorded on a session (nativeRow.MediaNotice): each is given once.
const (
	mediaNoticeNone = iota
	mediaNoticeWarned
	mediaNoticeHard
)

// MediaBudget is the inline media budget in bytes: EnvMediaBudget when it holds a positive integer, else
// DefaultMediaBudget.
func MediaBudget(getenv func(string) string) int64 {
	if n, err := strconv.ParseInt(strings.TrimSpace(getenv(EnvMediaBudget)), 10, 64); err == nil && n > 0 {
		return n
	}
	return DefaultMediaBudget
}

// inlineMediaBytes is how many bytes of pictures a request of the conversation carries: those after its last compaction.
func inlineMediaBytes(items []proto.Item) int64 {
	var n int64
	for _, it := range items {
		if it.Compact != nil {
			n = 0
		} else if it.Kind == proto.KindImage && it.Image != nil {
			n += int64(it.Image.Size)
		}
	}
	return n
}

// mediaNotice is the notice due ahead of a conversation's next input when its pictures, used bytes, have crossed a
// share of budget beyond the level already given, and the level it stands at; "" when none is due. The level falls with
// the pictures: a conversation that fills again after a compaction is told again.
func mediaNotice(used, budget int64, given int) (string, int) {
	if budget <= 0 {
		return "", given
	}
	percent := int(used * 100 / budget)
	level := mediaNoticeNone
	switch {
	case percent >= mediaHardPercent:
		level = mediaNoticeHard
	case percent >= mediaWarnPercent:
		level = mediaNoticeWarned
	}
	if level <= given {
		return "", level
	}
	return prompts.RenderMediaBudgetNotice(prompts.MediaBudgetNotice{Used: mebibytes(used), Budget: mebibytes(budget),
		Percent: percent, Hard: level == mediaNoticeHard}), level
}

// conversationMediaNotice is mediaNotice for the conversation of session s, from its history.
func (r *Runtime) conversationMediaNotice(s row) (string, int) {
	if r.cfg.History == nil || r.cfg.MediaBudget <= 0 || s.Conversation == "" {
		return "", s.MediaNotice
	}
	items, err := r.cfg.History(s.Conversation)
	if err != nil {
		return "", s.MediaNotice
	}
	return mediaNotice(inlineMediaBytes(items), r.cfg.MediaBudget, s.MediaNotice)
}

func mebibytes(n int64) string { return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20)) }
