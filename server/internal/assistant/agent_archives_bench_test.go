package assistant

import (
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// BenchmarkPublishListWithArchive is one session of a machine's 200 changing and its list told the hub
// (publishList), with the machine's archive keeping 0, 2,000 or 8,000 rows its node no longer lists (#6836): told
// whole (an older hub) and told apart (Hello.ArchivedApart).
func BenchmarkPublishListWithArchive(b *testing.B) {
	for _, records := range []int{0, 2000, 8000} {
		for _, apart := range []bool{false, true} {
			b.Run(fmt.Sprintf("records=%d/apart=%v", records, apart), func(b *testing.B) {
				f := newFakeHub()
				f.hello.Assistant.MachineID = "box"
				f.hello.Assistant.Machines = []string{"box"}
				f.hello.ArchivedApart = apart
				f.devices = []Device{{ID: "box", Home: "/home/u"}}
				d := newFleetDevs()
				d.add("box", "Computer")
				st := newFleetMem()
				s := New(Options{Hub: f, Devices: d, Store: func() Store { return st }})
				archive := map[string]agentArchive{}
				for i := range records {
					at := time.Unix(1600000000+int64(i), 0)
					sess := archiveSummary(proto.Session{MachineID: "box", SessionID: fmt.Sprintf("a%05d", i), Title: "An archived task",
						Cwd: "/code/example", Agent: "claude", UpdatedAt: at, LastText: strings.Repeat("x", 180)})
					archive[runtimeListID("box", sess.SessionID)] = agentArchive{Session: sess, Archived: true, ChangedAt: at}
				}
				if err := st.PutSetting(context.Background(), agentArchivesKey, archive); err != nil {
					b.Fatal(err)
				}
				list := make([]proto.Session, 200)
				for i := range list {
					list[i] = proto.Session{SessionID: fmt.Sprintf("s%03d", i), Cwd: "/code/example", Agent: "claude",
						Status: proto.StatusIdle, Title: "Example task", LastText: strings.Repeat("Example result. ", 32)}
				}
				d.setSessions("box", list)
				s.publishList("box")
				f.mu.Lock()
				f.told = nil
				f.mu.Unlock()
				b.ReportAllocs()
				n := 0
				for b.Loop() {
					n++
					list[n%len(list)].LastText = fmt.Sprintf("%512d", n)
					d.setSessions("box", list)
					s.publishList("box")
				}
				f.mu.Lock()
				told := 0
				for _, e := range f.told {
					told += len(e.params)
				}
				b.ReportMetric(float64(told)/float64(n), "told-B/op")
				f.mu.Unlock()
			})
		}
	}
}

// BenchmarkPublishListedArchives changes one row while the node continues to
// list its archived sessions. The bus writes each published event to a line.
func BenchmarkPublishListedArchives(b *testing.B) {
	const total = 300
	for _, tc := range []struct {
		name              string
		archived, changed int
	}{
		{"visible", 270, 0},
		{"archived", 270, total - 1},
		{"none", 0, 0},
	} {
		b.Run(tc.name, func(b *testing.B) {
			h := newLineHub(io.Discard, false)
			h.hello.ArchivedApart = true
			d := newFleetDevs()
			d.add("box", "Computer")
			st := newFleetMem()
			s := New(Options{Hub: h, Devices: d, Store: func() Store { return st }})
			at := time.Unix(1600000000, 0).UTC()
			list := make([]proto.Session, total)
			records := map[string]agentArchive{}
			for i := range list {
				list[i] = proto.Session{MachineID: "box", SessionID: fmt.Sprintf("s%03d", i), Cwd: "/code/app", Agent: "claude",
					Status: proto.StatusOffline, Title: "Example task", UpdatedAt: at, LastText: strings.Repeat("Example result. ", 12),
					Capabilities: &proto.SessionCapabilities{Read: true}}
				if i >= total-tc.archived {
					records[runtimeListID("box", list[i].SessionID)] = agentArchive{Session: archiveSummary(list[i]), Archived: true, ChangedAt: at}
				}
			}
			if err := st.PutSetting(b.Context(), agentArchivesKey, records); err != nil {
				b.Fatal(err)
			}
			d.setSessions("box", list)
			if got := len(s.publishList("box")); got != total-tc.archived {
				b.Fatalf("shown %d rows", got)
			}
			b.ReportAllocs()
			for b.Loop() {
				list[tc.changed].Rev++
				s.publishList("box")
			}
			visible, archived := b.N+1, 1
			if tc.changed >= total-tc.archived {
				visible, archived = archived, visible
			}
			if h.toldOf(assistantwire.EventFleetSessions) != visible || h.toldOf(assistantwire.EventFleetArchived) != archived {
				b.Fatalf("want %d visible and %d archived lists", visible, archived)
			}
		})
	}
}
