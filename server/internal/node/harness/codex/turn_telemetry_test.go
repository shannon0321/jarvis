package codex

import (
	"encoding/json"
	"io"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestCompanionTurnTelemetry(t *testing.T) {
	for _, dialect := range []string{"codex"} {
		t.Run(dialect, func(t *testing.T) {
			r := NewRuntime(Config{Dialect: dialect, Clock: clockFixture{}})
			r.ctx = t.Context()
			r.peer.Store(rpc.New("fixture", io.Discard))
			s := r.newSession(Profile{Name: dialect}, t.TempDir())
			p := &companion{r: r}
			event := func(method, data string) {
				t.Helper()
				var e nativeEvent
				if err := json.Unmarshal([]byte(data), &e); err != nil {
					t.Fatal(err)
				}
				if problem := p.notificationLocked(s, method, e); problem != "" {
					t.Fatal(problem)
				}
			}
			event("turn/started", `{"turn":{"id":"first"}}`)
			event("item/completed", `{"turnId":"first","item":{"id":"input","type":"userMessage","content":[{"type":"text","text":"go"}]}}`)
			event("thread/tokenUsage/updated", `{"turnId":"first","tokenUsage":{"total":{"totalTokens":42},"last":{"inputTokens":40,"cachedInputTokens":0,"outputTokens":2}}}`)
			event("turn/started", `{"turn":{"id":"first"}}`)
			event("thread/tokenUsage/updated", `{"turnId":"first","tokenUsage":{"total":{"totalTokens":42},"last":{"inputTokens":40,"cachedInputTokens":0,"outputTokens":2}}}`)
			event("item/completed", `{"turnId":"first","item":{"id":"answer","type":"agentMessage","text":"done"}}`)
			event("turn/completed", `{"turn":{"id":"first","durationMs":420}}`)
			event("turn/started", `{"turn":{"id":"next"}}`)
			event("thread/tokenUsage/updated", `{"turnId":"next","tokenUsage":{"total":{"totalTokens":45},"last":{"outputTokens":3}}}`)
			event("turn/completed", `{"turn":{"id":"first","durationMs":420}}`)
			event("turn/completed", `{"turn":{"id":"next"}}`)
			got := conversationlog.ProjectTurnTelemetry(s.items, false)
			if len(got) != 1 || got[0].Telemetry.TokenUsage != "reported" || *got[0].Telemetry.InputTokens != 40 ||
				*got[0].Telemetry.CachedTokens != 0 || *got[0].Telemetry.OutputTokens != 2 || *got[0].Telemetry.WallMS != 420 {
				t.Fatalf("foreground telemetry = %+v; items = %+v", got, s.items)
			}
			last := s.items[len(s.items)-1]
			if last.Kind != proto.KindTurnDuration || len(last.Usage) != 1 || last.Usage[0].Output != 3 ||
				last.Usage[0].ReportedFields.Input || !last.Usage[0].ReportedFields.Output {
				t.Fatalf("late completion crossed turns: %+v", last)
			}
		})
	}
}
