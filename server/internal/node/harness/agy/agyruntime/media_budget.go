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

// inputNotices reads one transcript projection for the next prompt. It is
// independent of the context callback settling the previous turn.
func (r *Runtime) inputNotices(s row, corrected int) (notice string, level, echo int) {
	if r.cfg.History == nil || s.Conversation == "" {
		return "", s.MediaNotice, 0
	}
	h, err := r.cfg.History(s.Conversation)
	if err != nil {
		return "", s.MediaNotice, 0
	}
	notice, level = mediaNotice(inlineMediaBytes(h.Items()), r.cfg.MediaBudget, s.MediaNotice)
	if echo = h.EchoStep(); echo > corrected {
		if notice != "" {
			notice += "\n\n"
		}
		notice += prompts.RenderReplyCorrection()
	}
	return notice, level, echo
}

func mebibytes(n int64) string { return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20)) }
