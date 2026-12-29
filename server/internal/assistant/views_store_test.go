package assistant

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/sdk/go/wire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// seedLiveCard stores a live card and its feed item, the rows an earlier build's tool left behind.
func seedLiveCard(ctx context.Context, database *managerstore.Store, v managerstore.AssistantViewRow, feed managerstore.FeedRow) error {
	if len(feed.Body) == 0 {
		feed.Body = json.RawMessage(`{}`)
	}
	return database.Transaction(ctx, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO assistant_views (id, conversation, machine_id, view, version, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`, v.ID, v.Conversation, v.MachineID, v.View, v.Version, v.CreatedAt, v.UpdatedAt); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO assistant_feed (id, conversation, at, kind, ref, body)
			VALUES ($1, $2, $3, $4, $5, $6)`, feed.ID, feed.Conversation, feed.At, feed.Kind, feed.Ref, feed.Body)
		return err
	})
}

func bumpLiveCard(ctx context.Context, database *managerstore.Store, conversation, id string, view json.RawMessage, at time.Time) error {
	return database.Transaction(ctx, func(tx *db.Tx) error {
		var version int64
		return tx.QueryRow(ctx, `UPDATE assistant_views SET view = $3, version = version + 1, updated_at = $4
			WHERE conversation = $1 AND id = $2 RETURNING version`, conversation, id, view, at).Scan(&version)
	})
}

// A live card an earlier build stored is read after a restart, with its feed position.
func TestLiveCardsPersistAcrossAssistantRestart(t *testing.T) {
	url := dbtest.Path(t)
	ctx := context.Background()
	database, err := managerstore.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	f := newFakeHub().withMachine()
	conversation := "view-test-" + randomHex(8)
	f.setSessions("server", proto.Session{SessionID: conversation, Assistant: true})
	at := time.Now().UTC()
	id := "view_" + randomHex(8)
	card := managerstore.AssistantViewRow{ID: id, Conversation: conversation, MachineID: "server", Version: 1, CreatedAt: at, UpdatedAt: at,
		View: json.RawMessage(`{"fallback":"Before","sections":[]}`)}
	if err := seedLiveCard(ctx, database, card, managerstore.FeedRow{ID: "feed_" + id, Conversation: conversation, Kind: "view", Ref: id, At: at}); err != nil {
		t.Fatal(err)
	}
	if err := bumpLiveCard(ctx, database, conversation, id, json.RawMessage(`{"fallback":"After","sections":[]}`), at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	resumed := newServiceOn(t, f, database)
	views, err := resumed.viewMemo.ConversationViews(ctx, conversation)
	var got wire.AssistantView
	if err == nil {
		err = json.Unmarshal(views[id], &got)
	}
	if err != nil || len(views) != 1 || got.Version != 2 || got.View.Fallback != "After" {
		t.Fatalf("%s %v", views[id], err)
	}
	items, _, err := resumed.feed(ctx, conversation, time.Time{})
	if err != nil || len(items) != 1 || items[0].Kind != "view" || items[0].Ref != id {
		t.Fatalf("%+v %v", items, err)
	}
}

// Two processes on one database, as the blue-green slots are during a switch: a card one rewrites is new in the other's
// next feed snapshot, although the other already cached the old version.
func TestViewsSnapshotFollowsAnotherProcess(t *testing.T) {
	url := dbtest.Path(t)
	ctx := context.Background()
	f := newFakeHub().withMachine()
	conversation := "view-test-" + randomHex(8)
	f.setSessions("server", proto.Session{SessionID: conversation, Assistant: true})
	open := func() (*Service, *managerstore.Store) {
		database, err := managerstore.Open(ctx, url)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(database.Close)
		return newServiceOn(t, f, database), database
	}
	blue, _ := open()
	_, green := open()
	at := time.Now().UTC()
	id := "view_" + randomHex(8)
	card := managerstore.AssistantViewRow{ID: id, Conversation: conversation, MachineID: "server", Version: 1, CreatedAt: at, UpdatedAt: at,
		View: json.RawMessage(`{"fallback":"Before","sections":[]}`)}
	if err := seedLiveCard(ctx, green, card, managerstore.FeedRow{ID: "feed_" + id, Conversation: conversation, Kind: "view", Ref: id, At: at}); err != nil {
		t.Fatal(err)
	}
	snapshot := func() wire.AssistantView {
		t.Helper()
		views, err := blue.viewMemo.ConversationViews(ctx, conversation)
		var got wire.AssistantView
		if err == nil {
			err = json.Unmarshal(views[id], &got)
		}
		if err != nil || len(views) != 1 {
			t.Fatalf("%+v %v", views, err)
		}
		return got
	}
	before := snapshot()
	if convs, _, _ := blue.viewMemo.Stats(); before.Version != 1 || before.View.Fallback != "Before" || convs != 1 {
		t.Fatalf("%+v, memo %d", before, convs)
	}
	if err := bumpLiveCard(ctx, green, conversation, id, json.RawMessage(`{"fallback":"After","sections":[]}`), at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	after := snapshot()
	if after.Version != 2 || after.View.Fallback != "After" || !after.UpdatedAt.After(before.UpdatedAt) {
		t.Fatalf("before %+v, after %+v", before, after)
	}
}
