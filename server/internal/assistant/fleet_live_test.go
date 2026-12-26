package assistant

import (
	"context"
	"maps"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestLiveLoopCoalescesChangesAfterAnImmediateRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newFleetDevs()
		s := New(Options{Hub: newFakeHub(), Devices: d})
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		go func() {
			s.liveLoop(ctx)
			close(done)
		}()
		check := func(want int) {
			t.Helper()
			synctest.Wait()
			if got := len(d.handedAttention()); got != want {
				t.Fatalf("got %d refreshes, want %d", got, want)
			}
		}
		s.liveChanged()
		check(1)
		for range 4 {
			time.Sleep(100 * time.Millisecond)
			s.liveChanged()
			check(1)
		}
		time.Sleep(100 * time.Millisecond)
		check(2)
		time.Sleep(time.Second)
		check(2)
		s.liveChanged()
		check(3)
		cancel()
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("refresh cooldown delayed shutdown")
		}
	})
}

func TestLiveFleetSkipsArchivedHistoryAndKeepsAttention(t *testing.T) {
	ft, rows := apartService(t)
	s := ft.s
	s.fleet.rep.quiet = map[[2]string]bool{{"mac", rows[4].SessionID}: true}
	s.agentDirs = &memAgentDirs{rules: map[string][]proto.HiddenAgentDir{
		"mac": {{Pattern: "/code/hidden", Enabled: true}},
	}}
	rows[4].Status = proto.StatusBlocked
	rows[5].Status, rows[5].Cwd = proto.StatusBlocked, "/code/hidden"
	rows[6].ParentSessionID = rows[0].SessionID
	ft.d.setSessions("mac", rows)
	card := proto.Interaction{ID: "ix-1", MachineID: "mac", SessionID: rows[0].SessionID, Kind: proto.IxPermission, Summary: "Run the tests"}
	putPending(s, &pending{ix: card})
	s.markTold(card)
	s.setMutes(assistantwire.Mutes{Sessions: []string{"mac/" + card.SessionID}})
	// The full inventory is the reference. Archived history has no actionable attention.
	whole := s.decorated("mac")
	s.projectOwnerAttention("mac", whole, false)
	var reference []fleetInput
	for i := range whole {
		row := &whole[i]
		if row.Quiet || row.HiddenByDirectory() {
			continue
		}
		reference = append(reference, fleetInput{Machine: "Mac", Session: row, Muted: s.mutedAs("mac", row.SessionID, row.SpaceName)})
	}
	ixs, told := s.visiblePendingCards()
	want := linkAttention("en", reference, ixs, told)
	if want.NeedsYou != 1 || !want.Items[0].Muted || want.Items[0].Notify {
		t.Fatalf("expected one muted permission: %+v", want)
	}
	check := func(kept map[string][]proto.Session) {
		t.Helper()
		agents, ixs, told := s.fleetInputsInto(kept)
		if got := linkAttention("en", agents, ixs, told); !reflect.DeepEqual(got, want) {
			t.Fatalf("attention = %+v, want %+v", got, want)
		}
		if len(agents) != len(whole)-8 {
			t.Fatalf("got %d agents, want %d after filtering", len(agents), len(whole)-8)
		}
	}
	kept := map[string][]proto.Session{}
	check(nil)
	check(kept)

	// A closed agent may still look blocked in the node's last snapshot.
	records := maps.Clone(*s.agentArchives.snapshot("mac"))
	key := runtimeListID("mac", rows[1].SessionID)
	rec := records[key]
	rec.ClosedAt = rec.ChangedAt
	records[key] = rec
	s.agentArchives.snapshots.Store("mac", &records)
	rows[1].Status = proto.StatusBlocked
	ft.d.setSessions("mac", rows)
	check(nil)
	check(kept)
}

func BenchmarkLiveFleetArchiveHistory(b *testing.B) {
	d := newFleetDevs()
	d.add("box", "Computer")
	s := New(Options{Hub: newFakeHub(), Devices: d})
	listed := liveRows("box", 1031, proto.StatusIdle)
	archived := liveRows("box", 2031, proto.StatusOffline)[31:]
	records := make(map[string]agentArchive, len(archived))
	for _, row := range archived {
		row.MachineID = "box"
		records[runtimeListID("box", row.SessionID)] = agentArchive{Session: archiveSummary(row), Archived: true, ChangedAt: row.UpdatedAt.Add(time.Hour)}
	}
	s.agentArchives.snapshots.Store("box", &records)
	d.setSessions("box", listed)
	putPending(s, &pending{ix: proto.Interaction{ID: "ix-1", MachineID: "box", SessionID: listed[0].SessionID, Kind: proto.IxPermission}})
	kept := map[string][]proto.Session{}
	if got := liveRoundOnce(s, kept); got.NeedsYou != 1 {
		b.Fatalf("expected one permission: %+v", got)
	}
	b.ReportAllocs()
	for b.Loop() {
		liveRoundOnce(s, kept)
	}
}
