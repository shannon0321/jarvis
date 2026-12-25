package external

import (
	"cmp"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type SessionDetails struct {
	Title, Cwd, Model  string
	Thread             Thread
	Joined, HasHistory bool
}

// ApplySession describes a loaded app-server row. The owner adds capabilities
// that require a host, a managed session, or persistent state.
func ApplySession(row *proto.Session, detail SessionDetails, rolloutParent, firstPrompt string) {
	row.ParentThreadID = cmp.Or(detail.Thread.Parent, rolloutParent)
	if detail.Title != "" && detail.Title != row.Title {
		row.Title = detail.Title
		if !row.TitleManual {
			row.TitleSource = proto.TitleSourceUnknown
			if firstPrompt != "" && codex.IsPromptTitle(row.Title, firstPrompt) {
				row.TitleSource = proto.TitleSourcePrompt
			}
		}
	}
	row.Cwd, row.Model = cmp.Or(detail.Cwd, row.Cwd), cmp.Or(detail.Model, row.Model)
	writable := detail.Thread.Parent == ""
	row.Capabilities.Send, row.Capabilities.Attach = writable, writable
	row.Capabilities.Approve = detail.Joined
	row.Capabilities.Interrupt = writable && detail.Thread.Turn != ""
	row.ReadOnlyReason = ""
	if !writable {
		row.ReadOnlyReason = "仅查看：这个子 Agent 由父 Agent 驱动"
	}
	if !detail.HasHistory {
		row.ReadOnlyReason = "此会话尚未生成本地历史，实时接入后可查看新输出"
	}
}
