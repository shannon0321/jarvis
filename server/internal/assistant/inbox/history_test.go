package inbox

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// Done items leave memory after inboxForget but their rows stay until inboxKeepHistory,
// when a round (at most every inboxPurgeEvery) or the next load deletes them.
func TestInboxDoneRowsOutliveMemory(t *testing.T) {
	h := newInboxHub(t)
	ctx := context.Background()
	now := time.Now()
	put := func(id string, done time.Time) {
		t.Helper()
		raw, _ := json.Marshal(&InboxItem{ID: id, Source: "mail", Kind: KindMail, UpdatedAt: done, DoneAt: &done})
		if err := h.st.PutInboxItem(ctx, id, raw, done, &done); err != nil {
			t.Fatal(err)
		}
	}
	rowKept := func(id string) bool {
		h.st.imu.Lock()
		defer h.st.imu.Unlock()
		_, ok := h.st.rows[id]
		return ok
	}
	put("mail:past", now.Add(-inboxKeepHistory-time.Hour)) // purged at load
	if err := h.Ready(ctx); err != nil {
		t.Fatal(err)
	}
	if rowKept("mail:past") {
		t.Fatal("the load kept a row done past inboxKeepHistory")
	}
	// Done past inboxForget while the manager runs: held until the next round.
	forgotten := now.Add(-inboxForget - time.Minute)
	put("mail:forgotten", forgotten)
	h.mu.Lock()
	h.items["mail:forgotten"] = &InboxItem{ID: "mail:forgotten", Source: "mail", Kind: KindMail, UpdatedAt: forgotten, DoneAt: &forgotten}
	h.mu.Unlock()
	put("mail:expiring", now.Add(-inboxKeepHistory-time.Minute)) // stored meanwhile; the round purges it
	h.mu.Lock()
	h.purgedAt = now.Add(-inboxPurgeEvery)
	h.mu.Unlock()
	h.collectInbox(ctx, roundPoll)
	h.mu.Lock()
	_, held := h.items["mail:forgotten"]
	h.mu.Unlock()
	if held {
		t.Fatal("the round kept an item done past inboxForget in memory")
	}
	if !rowKept("mail:forgotten") || rowKept("mail:expiring") {
		t.Fatalf("after the round: forgotten row kept %v (want true), expiring row kept %v (want false)",
			rowKept("mail:forgotten"), rowKept("mail:expiring"))
	}
	if list := h.List(true); len(list) != 0 {
		t.Fatalf("the list shows %d items", len(list))
	}
	// A round within inboxPurgeEvery of the last purge does not purge again.
	put("mail:later", now.Add(-inboxKeepHistory-time.Minute))
	h.collectInbox(ctx, roundPoll)
	if !rowKept("mail:later") {
		t.Fatal("a round purged again within inboxPurgeEvery")
	}
}

// Forgetting a source's data deletes its rows kept only as history too, and counts them.
func TestInboxForgetDeletesTheHistory(t *testing.T) {
	h := newInboxHub(t)
	ctx := context.Background()
	old := time.Now().Add(-30 * 24 * time.Hour)
	for _, it := range []*InboxItem{
		{ID: "example:old", Source: "example", UpdatedAt: old, DoneAt: &old},
		{ID: "mail:old", Source: "mail", UpdatedAt: old, DoneAt: &old},
	} {
		raw, _ := json.Marshal(it)
		if err := h.st.PutInboxItem(ctx, it.ID, raw, it.UpdatedAt, it.DoneAt); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.Ready(ctx); err != nil {
		t.Fatal(err)
	}
	before := h.in.pushes()
	if n, err := h.InboxForget(ctx, "example"); err != nil || n != 1 {
		t.Fatalf("forget: %d %v", n, err)
	}
	if h.st.rows["example:old"] != nil || h.st.rows["mail:old"] == nil || h.in.pushes() != before+1 {
		t.Fatalf("after forgetting: rows %v, %d pushes", h.st.rows, h.in.pushes()-before)
	}
	if n, err := h.InboxForget(ctx, "example"); err != nil || n != 0 || h.in.pushes() != before+1 {
		t.Fatalf("forget again: %d %v", n, err)
	}
}

// An item done 20 days ago (stored, not held in memory) still opens, read-only; filing it again finds no item, as
// before; reopening it takes its row back into memory and lists it again.
func TestInboxHistoryItemOpensAndComesBack(t *testing.T) {
	h := newInboxHub(t)
	ctx := context.Background()
	old := time.Now().Add(-20 * 24 * time.Hour)
	for _, id := range []string{"mail:a", "mail:d"} {
		it := &InboxItem{ID: id, Source: "mail", Kind: KindMail, Title: "示例", UpdatedAt: old, DoneAt: &old, DoneBy: "user",
			Context: "示例正文", Last: "7", Mail: &InboxMail{AccountID: "a1", Mailbox: "INBOX", UIDs: []uint32{7}, MessageID: "m@example.com",
				From: assistantwire.MailAddress{Email: "sender@example.com"}}}
		raw, _ := json.Marshal(it)
		if err := h.st.PutInboxItem(ctx, it.ID, raw, it.UpdatedAt, it.DoneAt); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.Ready(ctx); err != nil {
		t.Fatal(err)
	}
	held := func(id string) bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		_, ok := h.items[id]
		return ok
	}
	listed := func(id string) bool {
		for _, it := range h.List(true) {
			if it.ID == id {
				return it.DoneAt == nil
			}
		}
		return false
	}

	got, ok, err := h.OpenItem(ctx, "mail:a")
	if err != nil || !ok || got.ID != "mail:a" || got.Context != "示例正文" || got.DoneAt == nil || got.Last != "" {
		t.Fatalf("detail of a stored done item: %+v ok=%v err=%v", got, ok, err)
	}
	if held("mail:a") {
		t.Fatal("reading a stored done item took it into memory")
	}
	if _, ok, err := h.OpenItem(ctx, "mail:none"); err != nil || ok {
		t.Fatalf("an unknown item: ok=%v err=%v", ok, err)
	}

	// Filing it again: no item, nothing written.
	writes := func() int { h.st.imu.Lock(); defer h.st.imu.Unlock(); return h.st.ids["mail:a"] }
	before := writes()
	for _, dismiss := range []bool{false, true} {
		if _, err := h.SetDone(ctx, "mail:a", true, dismiss); !errors.Is(err, ErrNoItem) {
			t.Fatalf("done(dismiss=%v) on a stored done item: %v", dismiss, err)
		}
	}
	if writes() != before || held("mail:a") {
		t.Fatalf("filing a stored done item wrote it (%d writes) or took it into memory", writes()-before)
	}

	// Reopening.
	if out, err := h.SetDone(ctx, "mail:a", false, false); err != nil || out.DoneAt != nil {
		t.Fatalf("reopen: %+v %v", out, err)
	}
	h.st.imu.Lock()
	stored := h.st.done["mail:a"]
	h.st.imu.Unlock()
	if !listed("mail:a") || stored != nil {
		t.Fatalf("after the reopen: listed open %v, stored done %v", listed("mail:a"), stored)
	}
	if held("mail:d") {
		t.Fatal("an item nobody reopened came into memory")
	}
}

// Without a database there is no history to read or bring back: a done item memory forgot is gone.
func TestInboxHistoryItemWithoutADatabase(t *testing.T) {
	s := newTestInbox(testOptions{Logf: t.Logf})
	if err := s.Ready(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.OpenItem(context.Background(), "mail:gone"); err != nil || ok {
		t.Fatalf("detail: ok=%v err=%v", ok, err)
	}
	if _, err := s.SetDone(context.Background(), "mail:gone", false, false); !errors.Is(err, ErrNoItem) {
		t.Fatalf("reopen: %v", err)
	}
}
