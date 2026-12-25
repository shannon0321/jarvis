package inbox

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"testing"
	"time"
)

// cappedItems are two open items, inboxListDone+20 mail items done within the window a second apart (with two pairs
// done at the same moment, one pair across the cut), a GitHub item done last, and a mail item done past the window.
func cappedItems(now time.Time) []*InboxItem {
	items := []*InboxItem{
		{ID: "mail:open-1", Source: "mail", Kind: KindMail, Title: "open", Last: "o1"},
		{ID: "mail:open-2", Source: "mail", Kind: KindMail, Title: "open", Last: "o2"},
	}
	gh := now.Add(-time.Second)
	items = append(items, &InboxItem{ID: "github:done", Source: "github", Kind: "pr", Title: "pr", Last: "g", DoneAt: &gh,
		Connector: &InboxConnector{Thread: "t"}})
	for i := range inboxListDone + 20 {
		at := now.Add(-time.Minute - time.Duration(i)*time.Second)
		switch i {
		case 5, inboxListDone: // done at the same moment as the one before it (the second pair across the cut)
			at = now.Add(-time.Minute - time.Duration(i-1)*time.Second)
		}
		items = append(items, &InboxItem{ID: fmt.Sprintf("mail:d%03d", i), Source: "mail", Kind: KindMail, Title: "filed",
			Last: "d", DoneAt: &at, DoneBy: "user"})
	}
	aged := now.Add(-inboxKeepDone - time.Minute)
	return append(items, &InboxItem{ID: "mail:aged", Source: "mail", Kind: KindMail, Title: "filed long ago", Last: "a",
		DoneAt: &aged, DoneBy: "user"})
}

// newestDone is what a list should carry of items: every open one and the newest inboxListDone of those done within
// the window, newest done first and by id (descending) among those of the same moment.
func newestDone(items []*InboxItem, now time.Time, all bool) []string {
	var open, done []*InboxItem
	for _, it := range items {
		switch {
		case !all && it.Connector != nil:
		case it.DoneAt == nil:
			open = append(open, it)
		case !it.DoneAt.Before(now.Add(-inboxKeepDone)):
			done = append(done, it)
		}
	}
	sort.Slice(done, func(i, j int) bool {
		if !done[i].DoneAt.Equal(*done[j].DoneAt) {
			return done[i].DoneAt.After(*done[j].DoneAt)
		}
		return done[i].ID > done[j].ID
	})
	var out []string
	for _, it := range open {
		out = append(out, it.ID)
	}
	for _, it := range done[:min(len(done), inboxListDone)] {
		out = append(out, it.ID)
	}
	slices.Sort(out)
	return out
}

func seededInboxService(t *testing.T, items []*InboxItem) *Domain {
	t.Helper()
	s := newTestInbox(testOptions{Logf: t.Logf})
	if err := s.Ready(context.Background()); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	for _, it := range items {
		s.items[it.ID] = it
	}
	s.mu.Unlock()
	return s
}

func sortedItemIDs(items []InboxItem) []string {
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.ID)
	}
	slices.Sort(ids)
	return ids
}

// With more done items within the window than inboxListDone, the list carries every open item and only the newest
// inboxListDone done ones, with and without the connectors' items.
func TestInboxListCarriesTheNewestDone(t *testing.T) {
	now := time.Now()
	items := cappedItems(now)
	s := seededInboxService(t, items)
	for _, all := range []bool{true, false} {
		want := newestDone(items, now, all)
		if len(want) != 2+inboxListDone {
			t.Fatalf("all=%v: the fixture expects %d items, got %d", all, 2+inboxListDone, len(want))
		}
		ids := sortedItemIDs(s.List(all))
		if !slices.Equal(ids, want) {
			t.Fatalf("all=%v: listed %d items, want %d:\n got %v\nwant %v", all, len(ids), len(want), ids, want)
		}
	}
	// The cut falls between the two done at the same moment, by id: the larger is listed.
	ids := sortedItemIDs(s.List(false))
	last, next := fmt.Sprintf("mail:d%03d", inboxListDone), fmt.Sprintf("mail:d%03d", inboxListDone-1)
	if _, ok := slices.BinarySearch(ids, last); !ok {
		t.Fatalf("%s (the larger id of the pair at the cut) is not listed", last)
	}
	if _, ok := slices.BinarySearch(ids, next); ok {
		t.Fatalf("%s (the smaller id of the pair at the cut) is listed", next)
	}
	for _, id := range ids {
		if id == "mail:aged" || id == "github:done" {
			t.Fatalf("%s is listed without connectors or past the window", id)
		}
	}
}

// An item marked done now is the newest done item: the next list carries it however old it is and however many were
// done before it; the oldest one listed before leaves.
func TestInboxListCarriesWhatWasJustDone(t *testing.T) {
	now := time.Now()
	items := cappedItems(now)
	s := seededInboxService(t, items)
	s.mu.Lock()
	s.items["mail:open-2"].UpdatedAt = now.Add(-6 * 24 * time.Hour)
	s.mu.Unlock()
	first := sortedItemIDs(s.List(false))
	if _, err := s.SetDone(context.Background(), "mail:open-2", true, false); err != nil {
		t.Fatal(err)
	}
	after := s.List(false)
	ids := sortedItemIDs(after)
	if len(ids) != len(first)-1 { // one open item fewer, as many done ones
		t.Fatalf("listed %d items after one was done, %d before", len(ids), len(first))
	}
	found := false
	for _, it := range after {
		found = found || it.ID == "mail:open-2" && it.DoneAt != nil
	}
	if !found {
		t.Fatal("the item just marked done is not listed as done")
	}
	gone := fmt.Sprintf("mail:d%03d", inboxListDone) // the oldest listed without connectors
	if _, ok := slices.BinarySearch(ids, gone); ok {
		t.Fatalf("%s is still listed: the cut did not move", gone)
	}
}

// Done items outside the capped list still open directly by ID via OpenItem.
func TestInboxHistoryHoldsWhatTheListLeavesOut(t *testing.T) {
	now := time.Now()
	items := cappedItems(now)
	for i, it := range items {
		it.UpdatedAt = now.Add(-time.Duration(i) * time.Minute)
	}
	s := seededInboxService(t, items)
	listed := map[string]bool{}
	for _, it := range s.List(false) {
		listed[it.ID] = true
	}
	var left []string
	for _, it := range items {
		if it.DoneAt != nil && it.Connector == nil && !listed[it.ID] {
			left = append(left, it.ID)
		}
	}
	if len(left) < 20 {
		t.Fatalf("the list left out %d done items, want at least 20", len(left))
	}
	for _, id := range left {
		got, ok, err := s.OpenItem(context.Background(), id)
		if err != nil || !ok || got.ID != id {
			t.Fatalf("OpenItem(%s): %+v ok=%v err=%v", id, got, ok, err)
		}
	}
}
