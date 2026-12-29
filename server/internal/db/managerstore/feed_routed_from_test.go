package managerstore

import (
	"github.com/shannon0321/jarvis/server/internal/db"
	"reflect"
	"testing"
	"time"
)

func TestRoutedFeedRetainsAuthorMarkerAfterReopen(t *testing.T) {
	ctx := t.Context()
	path := migratedDatabase(t, db.ManagerSet)
	store, err := openSets(ctx, path, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	at := time.Date(2026, 11, 8, 12, 0, 0, 123456789, time.UTC)
	want := []FeedRow{
		{ID: "assistant-handoff", Conversation: "conversation", At: at, Kind: "routed", Ref: "todo",
			Body: []byte(`{"text":"Assistant handoff","from":"assistant"}`)},
		{ID: "owner-follow-up", Conversation: "conversation", At: at.Add(time.Nanosecond), Kind: "routed", Ref: "todo",
			Body: []byte(`{"text":"Owner follow-up"}`)},
	}
	for _, row := range want {
		if err := store.AppendFeed(ctx, row); err != nil {
			t.Fatal(err)
		}
	}
	store.Close()

	store, err = openSets(ctx, path, db.ManagerSet)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for _, row := range want {
		got, err := store.FeedItem(ctx, row.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, &row) {
			t.Fatalf("feed item %s: got %+v, want %+v", row.ID, got, row)
		}
	}
}
