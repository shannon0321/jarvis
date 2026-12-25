package assistant

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// fastJudgeRetry makes a failed judgment's second call come at once.
func fastJudgeRetry(t *testing.T) {
	t.Helper()
	old := taskDoneRetryAfter
	taskDoneRetryAfter = time.Millisecond
	t.Cleanup(func() { taskDoneRetryAfter = old })
}

func text(role, s string) proto.Item { return proto.Item{Kind: proto.KindText, Role: role, Text: s} }

const fullReport = "Super Relay 新空间加模型做完了：PR https://github.com/o/r/pull/77 已合并，已部署，接口实测返回新模型列表。"

// A replay of #3111's first case: the task's agent reported the work done; the user then asked it in its terminal
// "好了吗？" and it answered "好了，全部完成。" and stopped. The judge is given the earlier report with the short
// answer, and the task waits for review: no "stopped short" message.

// A transient judgment failure is asked again inline. A valid unsure verdict still tells the supervisor the hub could
// not tell, never that the agent stopped short.

// With no model set up for the judge, the supervisor hears that the judge has no model, not that the model erred: a
// retry will not mend it, and the supervisor reads the reply itself.

// #3111's second case: a task accepted by its review is opened again when its agent is sent more; that work, not
// judged done, tells the supervisor nothing ("stopped short" was wrong); judged done, it waits for review again.

// entryLine is a supervision message's first task line (what it says of the task, without the instructions).
func entryLine(msg string) string {
	for _, l := range strings.Split(msg, "\n") {
		if strings.HasPrefix(l, "1. Task") {
			return l
		}
	}
	return ""
}

func TestSplitLastTurn(t *testing.T) {
	q := text("user", "排队的")
	q.Queued = true
	items := []proto.Item{text("user", "做 A"), text("assistant", "A 做完了"), text("user", "好了吗？"), q, text("assistant", "好了")}
	earlier, last := splitLastTurn(items)
	if len(earlier) != 2 || len(last) != 3 {
		t.Fatalf("earlier %d, last %d", len(earlier), len(last))
	}
	if earlier, last := splitLastTurn(items[:2]); earlier != nil || len(last) != 2 {
		t.Fatalf("one turn: %v / %v", earlier, last)
	}
}

// A side turn (a peer's message, another conversation) never brings the earlier report along: only the user's own
// follow-up in the task's session does (#3111).
func TestEarlierReportNotForSideTurns(t *testing.T) {
	s, f, todo := newSupervisedService(t)
	f.pageTurns = true
	peer := text("user", "好了吗？")
	peer.From = "another-agent"
	f.setItems(text("assistant", fullReport), peer, text("assistant", "好了，全部完成。"))
	replies, _ := s.taskReplies(context.Background(), todoNow(s, todo.ID))
	if len(replies) != 1 || replies[0].Source != "peer" || replies[0].Earlier != "" {
		t.Fatalf("replies = %+v", replies)
	}
	f.setItems(text("assistant", fullReport), text("user", "好了吗？"), text("assistant", "好了，全部完成。"))
	replies, _ = s.taskReplies(context.Background(), todoNow(s, todo.ID))
	if len(replies) != 1 || replies[0].Source != "" || replies[0].Earlier != fullReport {
		t.Fatalf("own follow-up: %+v", replies)
	}
}
