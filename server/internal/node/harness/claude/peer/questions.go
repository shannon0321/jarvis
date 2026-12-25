package peer

import (
	"cmp"
	"path/filepath"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/claude"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const QuestionPrefix = "clq_"

// Question builds a card from a still-open native question and current process identity.
func Question(id, cwd, name, nameSource string, items []proto.Item, now time.Time, summary func() (title, cwd string)) (proto.Interaction, bool) {
	call := claude.PendingQuestion(items)
	if call == nil {
		return proto.Interaction{}, false
	}
	var ix proto.Interaction
	if !claude.PopulateQuestion(call.ToolInput, &ix) || proto.HasDuplicateQuestionText(ix.Questions) {
		return proto.Interaction{}, false // answers go by question text: alike-worded ones are answered with a reply
	}
	for i, q := range ix.Questions {
		if q.Options == nil {
			ix.Questions[i].Options = []proto.QuestionOption{}
		}
	}
	ix.ID = QuestionPrefix + harness.ShortHash(id+"\x00"+call.ToolUseID)
	ix.SessionID, ix.Agent, ix.ToolName, ix.ToolUseID = id, "claude", "AskUserQuestion", call.ToolUseID
	// No Skip: the inbox carries messages only, and any message to the session is taken as its answer.
	ix.CanCancel = false
	ix.Cwd = cwd
	ix.CreatedAt = call.TS.UTC()
	if call.TS.IsZero() {
		ix.CreatedAt = now.UTC()
	}
	ix.ExpiresAt = now.Add(24 * time.Hour).UTC()
	title, historyCwd := summary()
	ix.SessionTitle = title
	ix.Cwd = cmp.Or(ix.Cwd, historyCwd)
	if ix.SessionTitle == "" && nameSource != "derived" {
		ix.SessionTitle = name
	}
	if ix.SessionTitle == "" && ix.Cwd != "" {
		ix.SessionTitle = filepath.Base(ix.Cwd)
	}
	return ix, true
}
