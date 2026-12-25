package db

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func viewRows(id, conversation string, at time.Time) (AssistantViewRow, FeedRow) {
	v := AssistantViewRow{ID: id, Conversation: conversation, MachineID: "example-machine", View: json.RawMessage(`{"fallback":"Example","sections":[]}`), Version: 1, CreatedAt: at, UpdatedAt: at}
	f := FeedRow{ID: "feed_" + id, Conversation: conversation, At: at, Kind: "view", Ref: id, Body: json.RawMessage(`{}`)}
	return v, f
}

// seedAssistantView stores a live card and its feed item, the rows an earlier build's tool left.
func seedAssistantView(ctx context.Context, d *DB, v AssistantViewRow, feed FeedRow) error {
	tx, err := d.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	if _, err := tx.Exec(ctx, `INSERT INTO assistant_views (id, conversation, machine_id, view, version, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`, v.ID, v.Conversation, v.MachineID, v.View, v.Version, v.CreatedAt, v.UpdatedAt); err != nil {
		return err
	}
	body := feed.Body
	if len(body) == 0 {
		body = json.RawMessage(`{}`)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO assistant_feed (id, conversation, at, kind, ref, body)
		VALUES ($1, $2, $3, $4, $5, $6)`, feed.ID, feed.Conversation, feed.At, feed.Kind, feed.Ref, body); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// bumpAssistantView rewrites a live card at its next version when the stored one is expected, as an earlier build's
// update did; ErrAssistantViewVersion when it is not, ErrAssistantViewNotFound when there is no such card.
func bumpAssistantView(ctx context.Context, d *DB, conversation, id string, expected int64, view json.RawMessage, at time.Time) (*AssistantViewRow, error) {
	v, err := scanAssistantView(d.pool.writeRow(ctx, `UPDATE assistant_views SET view = $4, version = version + 1, updated_at = $5
		WHERE conversation = $1 AND id = $2 AND version = $3 RETURNING `+assistantViewColumns, conversation, id, expected, view, at))
	if !errors.Is(err, ErrAssistantViewNotFound) {
		return v, err
	}
	if _, err := d.AssistantView(ctx, conversation, id); err != nil {
		return nil, err
	}
	return nil, ErrAssistantViewVersion
}

func openViews(t *testing.T) *DB {
	d := open(t)
	if _, err := d.pool.Exec(context.Background(), `DELETE FROM assistant_views; DELETE FROM assistant_feed`); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestAssistantViewStoredWithFeed(t *testing.T) {
	d, ctx := openViews(t), context.Background()
	at := time.Now().UTC().Truncate(time.Microsecond)
	v, f := viewRows("view_one", "conversation-a", at)
	if err := seedAssistantView(ctx, d, v, f); err != nil {
		t.Fatal(err)
	}
	got, err := d.AssistantView(ctx, v.Conversation, v.ID)
	if err != nil || got.Version != 1 || got.MachineID != v.MachineID || !got.CreatedAt.Equal(at) {
		t.Fatalf("got %+v, %v", got, err)
	}
	if _, err := d.AssistantView(ctx, "conversation-b", v.ID); !errors.Is(err, ErrAssistantViewNotFound) {
		t.Fatalf("other conversation read: %v", err)
	}
	if _, err := bumpAssistantView(ctx, d, "conversation-b", v.ID, 1, json.RawMessage(`{}`), at); !errors.Is(err, ErrAssistantViewNotFound) {
		t.Fatalf("other conversation update: %v", err)
	}
	updated, err := bumpAssistantView(ctx, d, v.Conversation, v.ID, 1, json.RawMessage(`{"fallback":"Done","sections":[]}`), at.Add(time.Second))
	if err != nil || updated.Version != 2 || !updated.CreatedAt.Equal(at) {
		t.Fatalf("updated %+v, %v", updated, err)
	}
	if _, err := bumpAssistantView(ctx, d, v.Conversation, v.ID, 1, json.RawMessage(`{}`), at.Add(2*time.Second)); !errors.Is(err, ErrAssistantViewVersion) {
		t.Fatalf("stale update: %v", err)
	}
	feed, err := d.Feed(ctx, v.Conversation, time.Time{}, 10)
	if err != nil || len(feed) != 1 || feed[0].Ref != v.ID || !feed[0].At.Equal(at) {
		t.Fatalf("feed %+v, %v", feed, err)
	}
	list, err := d.AssistantViews(ctx, v.Conversation)
	if err != nil || len(list) != 1 || list[0].Version != 2 {
		t.Fatalf("views %+v, %v", list, err)
	}
	other, err := d.AssistantViews(ctx, "conversation-b")
	if err != nil || len(other) != 0 {
		t.Fatalf("other views %+v, %v", other, err)
	}
}

func TestAssistantViewKeysAndByID(t *testing.T) {
	d, ctx := openViews(t), context.Background()
	at := time.Now().UTC().Truncate(time.Microsecond)
	for _, row := range []struct{ id, conversation string }{{"view_a1", "conversation-a"}, {"view_a2", "conversation-a"}, {"view_b1", "conversation-b"}} {
		v, f := viewRows(row.id, row.conversation, at)
		if err := seedAssistantView(ctx, d, v, f); err != nil {
			t.Fatal(err)
		}
	}
	keys := func() map[string]AssistantViewKey {
		t.Helper()
		list, err := d.AssistantViewKeys(ctx, "conversation-a")
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]AssistantViewKey{}
		for _, k := range list {
			out[k.ID] = k
		}
		return out
	}
	before := keys()
	if len(before) != 2 || before["view_a1"].Version != 1 || before["view_a1"].Xmin == 0 {
		t.Fatalf("keys %+v", before)
	}
	const completedView = `{"fallback":"Done","sections":[]}`
	if _, err := bumpAssistantView(ctx, d, "conversation-a", "view_a1", 1, json.RawMessage(completedView), at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	updated := keys()
	if updated["view_a1"].Version != 2 || updated["view_a1"].Xmin == before["view_a1"].Xmin || updated["view_a2"] != before["view_a2"] {
		t.Fatalf("after update %+v, before %+v", updated, before)
	}
	// A rewrite that keeps the version (a migration, a manual repair) still advances the storage revision.
	if _, err := d.pool.Exec(ctx, `UPDATE assistant_views SET view = view WHERE id = 'view_a2'`); err != nil {
		t.Fatal(err)
	}
	if rewritten := keys()["view_a2"]; rewritten.Version != 1 || rewritten.Xmin == before["view_a2"].Xmin {
		t.Fatalf("rewrite %+v, before %+v", rewritten, before["view_a2"])
	}
	got, err := d.AssistantViewsByID(ctx, "conversation-a", []string{"view_a1", "view_b1", "view_missing"})
	if err != nil || len(got) != 1 || got[0].ID != "view_a1" || got[0].Version != 2 || got[0].Xmin != keys()["view_a1"].Xmin || string(got[0].View) != completedView {
		t.Fatalf("by id %+v, %v", got, err)
	}
	if none, err := d.AssistantViewsByID(ctx, "conversation-a", nil); err != nil || len(none) != 0 {
		t.Fatalf("no ids %+v, %v", none, err)
	}
}
