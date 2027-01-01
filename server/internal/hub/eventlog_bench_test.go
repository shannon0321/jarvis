package hub

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// BenchmarkEventLogAdd measures one broadcast's turn in a full event log, the
// hub's steady state: every add drops the oldest event. It runs under Hub.mu,
// which every broadcast and every connecting app waits on.
func BenchmarkEventLogAdd(b *testing.B) {
	body := map[string]any{"type": "sessions", "machine_id": "m1", "sessions": []map[string]string{{"id": "s1", "title": strings.Repeat("t", 300)}}}
	l := newEventLog()
	now := time.Now()
	for range eventLogMax {
		l.add(body, false, now)
	}
	b.ReportAllocs()
	for b.Loop() {
		l.add(body, false, now)
	}
	if len(l.events) != eventLogMax {
		b.Fatalf("log holds %d events", len(l.events))
	}
}

// BenchmarkBroadcastFanout measures one burst from 100 concurrent conversations.
// Each socket drains the complete burst before the next one starts.
func BenchmarkBroadcastFanout(b *testing.B) {
	for _, tc := range []struct {
		kind    string
		sockets int
	}{
		{"assistant_feed", 4},
		{"assistant_feed", 100},
		{"interaction", 100},
		{"machines", 100},
	} {
		b.Run(fmt.Sprintf("%s/sockets=%d", tc.kind, tc.sockets), func(b *testing.B) {
			h := &Hub{clients: map[*client]struct{}{}, events: newEventLog()}
			const streams = 100
			for i := range tc.sockets {
				c := &client{hub: h, role: roleFull, out: make(chan []byte, streams)}
				c.meta.Locale = string([]i18n.Lang{i18n.En, i18n.ZhHans}[i%2])
				c.canonicalContracts.Store(i%4 < 2)
				addTestClient(h, c)
			}

			var burst sync.WaitGroup
			var ticks [streams]chan struct{}
			for i := range ticks {
				id := fmt.Sprintf("session-%d", i)
				event := map[string]any{"type": tc.kind}
				switch tc.kind {
				case "assistant_feed":
					event["conversation"] = id
					event["item"] = map[string]any{"role": "assistant", "text": strings.Repeat("sample text ", 20)}
				case "interaction":
					event["interaction"] = proto.Interaction{SessionID: id, ToolName: "persona_settings"}
				case "machines":
					event["machines"] = []proto.Machine{{ID: id, Name: "Example"}}
				}
				tick := make(chan struct{}, 1)
				ticks[i] = tick
				defer close(tick)
				go func() {
					for range tick {
						h.broadcast(event)
						burst.Done()
					}
				}()
			}
			b.ReportAllocs()
			for b.Loop() {
				burst.Add(streams)
				for _, tick := range ticks {
					tick <- struct{}{}
				}
				burst.Wait()
				for c := range h.clients {
					if len(c.out) != streams || c.dropped.Load() {
						b.Fatal("incomplete broadcast")
					}
					for range streams {
						<-c.out
					}
				}
			}
		})
	}
}
