package nativearchive

import (
	"fmt"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestArchiveQueueBoundsEachMachineAndDrainsInOrder(t *testing.T) {
	t.Parallel()
	q := New()
	for i := range 160 {
		for _, m := range []string{"left", "right"} {
			if q.Admit(m, fmt.Sprint(i)) != (i < 4) {
				t.Fatal(m, i)
			}
		}
	}
	for _, m := range []string{"left", "right"} {
		for i := 4; i < 160; i++ {
			if k := q.Next(m); k != fmt.Sprint(i) {
				t.Fatal(k, i)
			}
		}
		for range 4 {
			if q.Next(m) != "" {
				t.Fatal("unexpected job")
			}
		}
	}
	if len(q) != 0 {
		t.Fatal(q)
	}
}

func TestOnlyStructuredArchiveRefusalsWaitForOwnershipChange(t *testing.T) {
	t.Parallel()
	now := time.Unix(100, 0)
	row := proto.Session{SessionID: "session", Agent: "agent"}
	stamp := Observe(now, "one", []proto.Session{row}).Owner(row.SessionID)
	r := Record{SessionID: row.SessionID, Archived: true, Wish: 3}
	held := r.Result(now, stamp, "archive", Answer{Native: Unsupported}, nil)
	if held.Due(now.Add(time.Hour), stamp, time.Minute, 30*time.Minute) {
		t.Fatal("same inventory retried")
	}
	if held.Due(now.Add(time.Hour), Observe(now.Add(time.Hour), "one", []proto.Session{row}).Owner(row.SessionID), time.Minute, 30*time.Minute) {
		t.Fatal("reconnect retried")
	}
	changed := row
	changed.SourceInstanceID = "driver"
	absent := stamp
	absent.Present = false
	for _, newOwner := range []Owner{Observe(now, "two", []proto.Session{row}).Owner(row.SessionID), Observe(now, "one", []proto.Session{changed}).Owner(row.SessionID), absent} {
		if !held.Due(now, newOwner, time.Minute, 30*time.Minute) {
			t.Fatal("changed owner ignored")
		}
	}
	for _, refusal := range []*rpc.Error{{Message: "invalid session id"}, {Message: "unknown method archive"},
		{Message: "offline"}, {Code: proto.CodeNotFound, Message: "the runtime does not hold the session"}} {
		transient := r.Result(now, stamp, "archive", Answer{}, refusal)
		if transient.State != Pending || transient.Blocked != nil || transient.Tries != 1 || !transient.Due(now.Add(2*time.Minute), stamp, time.Minute, 30*time.Minute) {
			t.Fatal(transient)
		}
		retry := transient.Result(now, stamp, "archive", Answer{}, &rpc.Error{Code: "native_archive_busy"})
		if retry.Due(now.Add(119*time.Second), stamp, time.Minute, 30*time.Minute) || !retry.Due(now.Add(3*time.Minute), stamp, time.Minute, 30*time.Minute) {
			t.Fatal(retry)
		}
	}
}

func TestPendingArchiveRetriesSpreadAcrossInventories(t *testing.T) {
	t.Parallel()
	now := time.Unix(100, 0)
	for _, tries := range []int{1, 16} {
		lower := time.Minute
		if tries > 1 {
			lower = 29 * time.Minute
		}
		var early int
		for i := range 160 {
			r := Record{SessionID: fmt.Sprint(i), At: now, State: Pending, Tries: tries}
			due := func(d time.Duration) bool { return r.Due(now.Add(d), Owner{}, time.Minute, 30*time.Minute) }
			if due(lower-time.Millisecond) || !due(lower+time.Minute) {
				t.Fatal(i)
			}
			if due(lower + 30*time.Second) {
				early++
			}
		}
		if early == 0 || early == 160 {
			t.Fatal(early)
		}
	}
}

func TestAToolThatKeepsFailingIsAskedAgainOnlyWhenItsOwnerChanges(t *testing.T) {
	now := time.Unix(1000, 0)
	owner := Owner{Agent: "codex", Version: "one", Present: true}
	fail := func(r Record, code string) Record {
		now = now.Add(24 * time.Hour)
		return r.Result(now, owner, "session.archive", Answer{}, &rpc.Error{Code: code, Message: "tool failed"})
	}
	due := func(r Record, o Owner) bool { return r.Due(now.Add(24*time.Hour), o, time.Second, time.Hour) }
	r, busy := Record{Archived: true, State: Pending}, Record{Archived: true, State: Pending}
	for n := 1; n <= failedMost; n++ {
		if n > 1 && !due(r, owner) {
			t.Fatalf("given up after %d tries, want %d", n-1, failedMost)
		}
		r, busy = fail(r, codeFailed), fail(busy, "native_archive_busy")
	}
	if due(r, owner) || r.View().State != Pending || r.View().Error == "" {
		t.Fatalf("after %d failures: due %v, shown as %+v", failedMost, due(r, owner), r.View())
	}
	if !due(busy, owner) {
		t.Fatal("a session that was only busy is not archived once it stops")
	}
	updated := owner
	updated.Version = "two"
	if !due(r, updated) {
		t.Fatal("an updated computer is not asked again")
	}
}
