package runnergen

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/rpc"
)

type batchFixture struct {
	*fakeRunner
	onRelease        func()
	onCommit         func()
	releases, adopts int
	commits          int
	losePrepare      bool
	loseReply        bool
	loseCommit       bool
	processless      []string
}

func (*batchFixture) SupportsOfflineBatch(context.Context) bool  { return true }
func (*batchFixture) AllOffline() bool                           { return true } // the previous inventory can lag admission
func (f *batchFixture) OfflineSessions(context.Context) []string { return f.processless }

func (f *batchFixture) SnapshotOffline(_ context.Context, entries []OfflineMove) ([]OfflineMove, error) {
	reply := slices.Clone(entries)
	for i := range reply {
		e := &reply[i]
		if _, ok := f.sessions[e.ID]; ok {
			digest := "fixture"
			e.Before = &digest
		} else {
			e.Err = &rpc.Error{Code: "not_found"}
		}
	}
	return reply, nil
}

func (f *batchFixture) ReleaseOffline(_ context.Context, entries []OfflineMove, commit bool) ([]OfflineMove, error) {
	if commit {
		f.commits++
		if f.onCommit != nil {
			f.onCommit()
		}
	} else {
		f.releases++
		if f.onRelease != nil {
			f.onRelease()
		}
	}
	out := slices.Clone(entries)
	for i := range out {
		e := &out[i]
		if f.sessions[e.ID] {
			e.Err = &rpc.Error{Code: codeBusy}
			continue
		}
		if _, exists := f.sessions[e.ID]; !exists {
			e.Err = &rpc.Error{Code: "not_found"}
		} else if commit {
			delete(f.sessions, e.ID)
		} else {
			e.Record, _ = json.Marshal(e.ID)
		}
	}
	if !commit && f.losePrepare || commit && f.loseCommit {
		return nil, errors.New("offline release reply lost")
	}
	return out, nil
}

func (f *batchFixture) AdoptOffline(_ context.Context, entries []OfflineMove) ([]OfflineMove, error) {
	f.adopts++
	for _, e := range entries {
		f.sessions[e.ID] = false
	}
	if f.loseReply {
		return nil, errors.New("reply lost after storing the batch")
	}
	return slices.Clone(entries), nil
}

func fixtureRunner(kind string, serial int, draining bool) *fakeRunner {
	role := Serving
	if draining {
		role = Draining
	}
	return &fakeRunner{conn: Conn{Serial: serial, Born: time.Unix(int64(serial), 0), Kind: kind, Drain: role},
		sessions: map[string]bool{}, offline: map[string]bool{}}
}

func TestOfflineBatchFollowsEveryLiveHandover(t *testing.T) {
	t.Parallel()
	old := &batchFixture{fakeRunner: fixtureRunner("agy", 1, true)}
	target := &batchFixture{fakeRunner: fixtureRunner("agy", 2, false)}
	legacy := fixtureRunner("codex", 3, true)
	legacyTarget := &batchFixture{fakeRunner: fixtureRunner("codex", 4, false)}
	for i := range 1000 {
		id := fmt.Sprintf("history-%04d", i)
		old.sessions[id] = false
		old.processless = append(old.processless, id)
	}
	for i := range 10 {
		legacy.sessions[fmt.Sprintf("live-%d", i)] = false
	}
	legacy.sessions["legacy-history"], legacy.offline["legacy-history"] = false, true
	legacy.sessions["active-turn"] = true
	var live int
	var writes, beforeBatch int
	var batchStart time.Time
	var batchElapsed time.Duration
	m := Open(filepath.Join(t.TempDir(), "epochs.json"))
	if err := m.storeLive("interrupted-live", &Pending{Kind: "codex", Record: json.RawMessage(`{"session_id":"interrupted-live"}`), From: registration(legacy.Conn())}, false); err != nil {
		t.Fatal(err)
	}
	write := m.write
	m.write = func(path string, data []byte, mode os.FileMode) error {
		writes++
		err := write(path, data, mode)
		if !batchStart.IsZero() && writes-beforeBatch == 2 {
			batchElapsed = time.Since(batchStart)
		}
		return err
	}
	old.onRelease = func() {
		if live != 10 {
			t.Fatalf("offline release preceded live handover %d/10", live)
		}
		beforeBatch = writes
		batchStart = time.Now()
		// An input admitted after the inventory was captured must survive the batch.
		old.sessions["history-0000"] = true
	}
	var adopted int
	c := &Coordinator{Moves: m, OnMoved: func(id string, _, _ Runner) {
		if id != "legacy-history" {
			if !legacyTarget.Owns("interrupted-live") {
				t.Fatal("the live receipt did not recover before the next live handover")
			}
			live++
		}
	}, OnBatchMoved: func(ids []string, _, _ Runner) {
		adopted = len(ids)
		if writes-beforeBatch != 1 || Open(m.path).pending(ids[0]) == nil {
			t.Fatal("the released records were not durably journaled before adoption")
		}
	}}
	c.Pass(t.Context(), []Runner{old, target, legacy, legacyTarget})
	if old.releases != 1 || old.commits != 1 || target.adopts != 1 || legacyTarget.adopts != 0 || adopted != 999 || len(target.sessions) != 999 ||
		len(old.sessions) != 1 || !old.sessions["history-0000"] || !legacy.sessions["active-turn"] || len(legacyTarget.sessions) != 12 {
		t.Fatalf("releases=%d adoptions=%d accepted=%d target=%d live on source=%d legacy target=%d",
			old.releases, target.adopts, adopted, len(target.sessions), len(old.sessions), len(legacyTarget.sessions))
	}
	if writes-beforeBatch != 5 || m.Epoch("history-0999") != 1 || m.Epoch("history-0000") != 0 || m.Busy() || len(m.Unfinished()) != 0 {
		t.Fatalf("offline writes=%d including legacy row; unfinished=%d", writes-beforeBatch, len(m.Unfinished()))
	}
	t.Logf("10 live handovers first. 999/1000 offline adopted in one batch with two journal writes. One new turn held. Offline batch %s.", batchElapsed)
}

func TestOfflineBatchKeepsItsRecordsWhenTheReleaseReplyIsLost(t *testing.T) {
	t.Parallel()
	old := &batchFixture{fakeRunner: fixtureRunner("codex", 1, true), losePrepare: true}
	target := &batchFixture{fakeRunner: fixtureRunner("codex", 2, false)}
	old.sessions["offline"], old.offline["offline"] = false, true
	path := filepath.Join(t.TempDir(), "epochs.json")
	c := &Coordinator{Moves: Open(path)}
	runners := []Runner{old, target}
	c.Pass(t.Context(), runners)
	if !old.Owns("offline") || old.commits != 0 || target.Owns("offline") || Open(path).pending("offline") != nil {
		t.Fatal("a lost preparation reply discarded the source record")
	}
	old.losePrepare, old.loseCommit = false, true
	c = &Coordinator{Moves: Open(path)}
	c.Pass(t.Context(), runners)
	if old.Owns("offline") || target.Owns("offline") || Open(path).pending("offline") == nil || target.adopts != 0 {
		t.Fatal("a lost commit reply discarded the pending record or adopted without a source receipt")
	}
	old.loseCommit = false
	c = &Coordinator{Moves: Open(path)}
	c.Pass(t.Context(), []Runner{target})
	if target.adopts != 0 || Open(path).pending("offline") == nil {
		t.Fatal("a disconnected source was treated as a confirmed release")
	}
	c.Pass(t.Context(), runners)
	if Open(path).Epoch("offline") != 1 || target.adopts != 1 || old.releases != 2 {
		t.Fatal("replay after a lost commit reply did not converge on the original adoption epoch")
	}
}

func TestOfflineBatchDoesNotAdoptARecordTheSourceStillNeeds(t *testing.T) {
	t.Parallel()
	old := &batchFixture{fakeRunner: fixtureRunner("codex", 1, true)}
	next := &batchFixture{fakeRunner: fixtureRunner("codex", 2, false)}
	old.sessions["offline"], old.offline["offline"] = false, true
	old.onCommit = func() { old.sessions["offline"] = true }
	m := Open(filepath.Join(t.TempDir(), "epochs.json"))
	c := &Coordinator{Moves: m}
	c.Pass(t.Context(), []Runner{old, next})
	if old.commits != 1 || !old.sessions["offline"] || next.adopts != 0 || len(m.Unfinished()) != 0 {
		t.Fatal("the successor received a snapshot the source refused to release")
	}
}

func TestOfflineBatchDoesNotCommitARecordTheHostCouldNotKeep(t *testing.T) {
	t.Parallel()
	old := &batchFixture{fakeRunner: fixtureRunner("codex", 1, true)}
	next := &batchFixture{fakeRunner: fixtureRunner("codex", 2, false)}
	old.sessions["offline"], old.offline["offline"] = false, true
	m := Open(filepath.Join(t.TempDir(), "epochs.json"))
	m.write = func(string, []byte, os.FileMode) error { return errors.New("test journal write failure") }
	c := &Coordinator{Moves: m}
	c.Pass(t.Context(), []Runner{old, next})
	if old.releases != 1 || old.commits != 0 || !old.Owns("offline") || next.adopts != 0 || len(m.Unfinished()) != 0 {
		t.Fatal("an undurable snapshot left its source")
	}
}

func TestOfflineBatchResumesAtTheSameEpochAfterALostReply(t *testing.T) {
	t.Parallel()
	old := &batchFixture{fakeRunner: fixtureRunner("agy", 1, true)}
	target := &batchFixture{fakeRunner: fixtureRunner("agy", 2, false), loseReply: true}
	old.sessions["offline"], old.offline["offline"] = false, true
	path := filepath.Join(t.TempDir(), "epochs.json")
	c := &Coordinator{Moves: Open(path)}
	c.Pass(t.Context(), []Runner{old, target})
	if c.Moves.Busy() || c.Moves.pending("offline") == nil || c.Moves.Epoch("offline") != 0 || !target.Owns("offline") || old.Owns("offline") {
		t.Fatal("an unacknowledged adoption did not leave a recoverable pending record")
	}
	target.loseReply = false
	next := &Coordinator{Moves: Open(path)}
	next.Pass(t.Context(), []Runner{old, target})
	if target.adopts != 2 || old.releases != 1 || old.Owns("offline") || next.Moves.Epoch("offline") != 1 || len(next.Moves.Unfinished()) != 0 {
		t.Fatalf("release=%d adoption=%d epoch=%d unfinished=%d", old.releases, target.adopts, next.Moves.Epoch("offline"), len(next.Moves.Unfinished()))
	}
}

func TestNewWorkRefusalPreventsRetirementOnAStaleOfflineInventory(t *testing.T) {
	t.Parallel()
	old := &batchFixture{fakeRunner: fixtureRunner("agy", 1, true)}
	target := &batchFixture{fakeRunner: fixtureRunner("agy", 2, false)}
	old.sessions["session"], old.offline["session"] = false, true
	old.onRelease = func() { old.sessions["session"] = true }
	now := time.Unix(100, 0)
	c := &Coordinator{Moves: Open(""), Clock: func() time.Time { return now }, RetireEmpty: func(Runner) {
		t.Fatal("a runner that refused release as busy was retired on its stale inventory")
	}, wedged: map[int64]time.Time{registration(old.Conn()): now.Add(-WedgedOfflineAfter)}}
	c.Pass(t.Context(), []Runner{old, target})
	if old.releases != 1 || !old.sessions["session"] || len(c.wedged) != 0 {
		t.Fatalf("release=%d active=%v pending retirements=%d", old.releases, old.sessions, len(c.wedged))
	}
}

func TestOfflineWriterSurvivesPruningAndUnobservedReconnect(t *testing.T) {
	t.Parallel()
	a := &batchFixture{fakeRunner: fixtureRunner("agy", 1, true)}
	b := &batchFixture{fakeRunner: fixtureRunner("agy", 2, false)}
	c := &batchFixture{fakeRunner: fixtureRunner("agy", 3, false)}
	for i := range 4097 {
		id := fmt.Sprint(i)
		a.sessions[id], a.offline[id] = false, true
	}
	coord := &Coordinator{Moves: Open("")}
	coord.Pass(t.Context(), []Runner{a, b})
	for i := range 4097 {
		if epoch, err := coord.Writer(t.Context(), fmt.Sprint(i), b); err != nil || epoch != 1 {
			t.Fatalf("row %d lost epoch: %d %v", i, epoch, err)
		}
	}
	a.sessions["1"], a.offline["1"] = false, true
	a.sessions["2"], a.offline["2"] = false, false
	coord.Pass(t.Context(), []Runner{a, c})
	if c.Owns("1") || c.Owns("2") || !a.Owns("1") || !a.Owns("2") {
		t.Fatal("stale rows displaced a disconnected committed writer")
	}
}

func TestOfflineLostReplyStaysPinnedToOriginalTarget(t *testing.T) {
	t.Parallel()
	a := &batchFixture{fakeRunner: fixtureRunner("codex", 1, true)}
	b := &batchFixture{fakeRunner: fixtureRunner("codex", 2, false), loseReply: true}
	c := &batchFixture{fakeRunner: fixtureRunner("codex", 3, false)}
	a.sessions["s"], a.offline["s"] = false, true
	path := filepath.Join(t.TempDir(), "epochs")
	coord := &Coordinator{Moves: Open(path)}
	coord.Pass(t.Context(), []Runner{a, b})
	coord = &Coordinator{Moves: Open(path)}
	coord.Pass(t.Context(), []Runner{a, c})
	if c.adopts != 0 || !coord.Moves.Parked("s") {
		t.Fatal("replayed the same epoch onto a different runner")
	}
	b.loseReply = false
	coord.Pass(t.Context(), []Runner{a, b, c})
	if !b.Owns("s") || c.Owns("s") || coord.Moves.Owner("s") != registration(b.Conn()) {
		t.Fatal("lost the pinned owner")
	}
}

type busyTarget struct{ *batchFixture }

func (b busyTarget) AdoptOffline(ctx context.Context, in []OfflineMove) ([]OfflineMove, error) {
	reply := slices.Clone(in)
	for i := range reply {
		b.sessions[reply[i].ID] = true
		reply[i].Err = &rpc.Error{Code: codeBusy}
	}
	return reply, nil
}

func TestBusyOfflineTargetKeepsItsProvenEarlierLease(t *testing.T) {
	t.Parallel()
	a := &batchFixture{fakeRunner: fixtureRunner("agy", 1, true)}
	b := busyTarget{&batchFixture{fakeRunner: fixtureRunner("agy", 2, false)}}
	a.sessions["s"], a.offline["s"] = false, true
	c := &Coordinator{Moves: Open("")}
	c.Pass(t.Context(), []Runner{a, b})
	if epoch, err := c.Writer(t.Context(), "s", b); err != nil || epoch != 0 || c.Moves.Owner("s") != registration(b.Conn()) {
		t.Fatalf("lost earlier live writer: %d %v", epoch, err)
	}
}
