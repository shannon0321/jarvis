package assistant

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The assistant sees the same three states as clients, including working agents whose workflows need time.
func TestAgentsListShowsUltracode(t *testing.T) {
	on, off := true, false
	f := newFakeHub()
	f.setSessions("box",
		proto.Session{SessionID: "needson", Title: "审查方案", State: proto.StateNeedsYou, Ultracode: &on, UpdatedAt: time.Now()},
		proto.Session{SessionID: "doneoff", Title: "修复测试", State: proto.StateUnread, Ultracode: &off, UpdatedAt: time.Now()},
		proto.Session{SessionID: "unknown", Title: "读代码", State: proto.StateWorking},
		proto.Session{SessionID: "workingon", Title: "实现功能", State: proto.StateWorking, Ultracode: &on},
		proto.Session{SessionID: "assistant", Title: "主对话", State: proto.StateWorking, Assistant: true, Ultracode: &on})
	s := newStorelessService(t, f)
	text := s.describeAgents(context.Background(), "all", "", "")
	for _, line := range strings.Split(text, "\n") {
		switch {
		case strings.Contains(line, "session_id=needson"), strings.Contains(line, "session_id=workingon"):
			if !strings.Contains(line, "ultracode=on") {
				t.Errorf("on missing: %s", line)
			}
		case strings.Contains(line, "session_id=doneoff"):
			if !strings.Contains(line, "ultracode=off") {
				t.Errorf("off missing: %s", line)
			}
		case strings.Contains(line, "session_id=unknown"):
			if strings.Contains(line, "ultracode=") {
				t.Errorf("unknown claimed a value: %s", line)
			}
		}
	}
	if strings.Contains(text, "session_id=assistant") || strings.Count(text, "ultracode=") != 3 {
		t.Fatalf("agents_list lost state or included the assistant:\n%s", text)
	}
}
