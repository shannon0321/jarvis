package codex

import (
	"encoding/json"
	"io"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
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

func TestCompanionIdleCompactionUsesItsOwnTurn(t *testing.T) {
	t.Parallel()
	r := NewRuntime(Config{Clock: clockFixture{}})
	s := r.newSession(Profile{Name: "codex"}, t.TempDir())
	p := &companion{r: r}
	s.process = p
	harness.StartContext(&s.row, "fixture-thread", nil)
	reject := false
	p.wire = BindWire(func(frame []byte) error {
		var request Message
		if err := json.Unmarshal(frame, &request); err != nil {
			return err
		}
		if request.Method != "thread/compact/start" {
			t.Fatalf("unexpected native request %s", request.Method)
		}
		reply := Message{ID: request.ID, Result: json.RawMessage("{}")}
		if reject {
			reply.Error = &RPCError{Code: -32602, Message: "compaction refused"}
		}
		p.wire.Receive(reply)
		return nil
	}, t.Context().Done(), nil)
	event := func(method, data string) {
		t.Helper()
		var e nativeEvent
		if err := json.Unmarshal([]byte(data), &e); err != nil {
			t.Fatal(err)
		}
		if why := p.notificationLocked(s, method, e); why != "" {
			t.Fatalf("%s: %s", method, why)
		}
	}
	event("turn/started", `{"turn":{"id":"owner-turn"}}`)
	event("thread/tokenUsage/updated", `{"turnId":"owner-turn","tokenUsage":{"total":{"totalTokens":110},"last":{"inputTokens":100}}}`)
	event("turn/completed", `{"turn":{"id":"owner-turn"}}`)

	if err := r.compact(t.Context(), s, "fixture-thread"); err != nil {
		t.Fatal(err)
	}
	event("thread/compacted", `{"turnId":"owner-turn"}`)
	event("item/completed", `{"turnId":"unbound","item":{"id":"wrong","type":"contextCompaction"}}`)
	if s.row.Compaction == nil || s.row.Facets.NativeContext.Cycle != 0 || s.row.ContextTokens != 100 {
		t.Fatalf("an unbound notification completed the running compaction: %+v", s.row.Facets.NativeContext)
	}

	before := len(s.items)
	event("item/started", `{"turnId":"compact-turn","item":{"id":"compact","type":"contextCompaction"}}`)
	event("thread/compacted", `{"turnId":"compact-turn"}`)
	event("item/completed", `{"turnId":"compact-turn","item":{"id":"compact","type":"contextCompaction"}}`)
	event("thread/tokenUsage/updated", `{"turnId":"owner-turn","tokenUsage":{"total":{"totalTokens":250},"last":{"inputTokens":200}}}`)
	event("turn/completed", `{"turn":{"id":"compact-turn"}}`)
	if o := s.row.Facets.NativeContext; s.row.Compaction != nil || o.Cycle != 1 || o.UsedTokens != nil ||
		s.row.ContextTokens != 0 || len(s.items) != before+1 {
		t.Fatalf("want one checkpoint and cleared occupancy, got %+v, legacy %d, items %+v", o, s.row.ContextTokens, s.items)
	}

	reject = true
	if err := r.compact(t.Context(), s, "fixture-thread"); err == nil {
		t.Fatal("refused RPC succeeded")
	}
	event("item/started", `{"turnId":"unused","item":{"id":"unused","type":"contextCompaction"}}`)
	event("thread/compacted", `{"turnId":"unused"}`)
	event("turn/started", `{"turn":{"id":"next-turn"}}`)
	event("thread/tokenUsage/updated", `{"turnId":"next-turn","tokenUsage":{"total":{"totalTokens":135},"last":{"inputTokens":20}}}`)
	if o := s.row.Facets.NativeContext; s.row.Compaction != nil ||
		o.Cycle != 1 || o.UsedTokens == nil || *o.UsedTokens != 20 || s.row.ContextTokens != 20 {
		t.Fatalf("next owner request = %+v, legacy %d", o, s.row.ContextTokens)
	}
}
