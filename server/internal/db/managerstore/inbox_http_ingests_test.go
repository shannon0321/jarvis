package managerstore

import (
	"context"
	"encoding/json"
	"github.com/shannon0321/jarvis/server/internal/db"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
)

func TestClaimInboxHTTPIngestAtomicAndIdempotent(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := dbtest.Path(t)

	store, err := openSets(ctx, path, db.ManagerSet)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(store.Close)

	t1 := time.Date(2026, 12, 8, 5, 0, 0, 0, time.UTC)
	rec := InboxHTTPIngest{
		Source:        "ci-alerts",
		ExternalID:    "run-42",
		ItemID:        "http:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		DeliverToMain: true,
		MainStatus:    "pending",
		OnceID:        "http-inbox-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		CreatedAt:     t1,
		UpdatedAt:     t1,
	}
	rawItem := []byte(`{"id":"http:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","source":"http","title":"Build failed"}`)
	got, created, err := store.ClaimInboxHTTPIngest(ctx, rec, InboxRow{
		ID:        rec.ItemID,
		Data:      rawItem,
		UpdatedAt: t1,
	})
	if err != nil {
		t.Fatalf("ClaimInboxHTTPIngest first: %v", err)
	}
	if !created {
		t.Fatalf("expected created=true on first claim")
	}
	if got.ItemID != rec.ItemID || !got.DeliverToMain || got.MainStatus != "pending" {
		t.Fatalf("unexpected first claim result: %+v", got)
	}

	// Verify inbox_items row was written atomically.
	var loaded [][]byte
	if err := store.InboxItems(ctx, t1.Add(-time.Hour), func(raw []byte) error {
		cp := append([]byte(nil), raw...)
		loaded = append(loaded, cp)
		return nil
	}); err != nil {
		t.Fatalf("InboxItems: %v", err)
	}
	if len(loaded) != 1 {
		t.Fatalf("expected 1 inbox item, got %d", len(loaded))
	}
	var decoded map[string]any
	if err := json.Unmarshal(loaded[0], &decoded); err != nil {
		t.Fatalf("unmarshal item: %v", err)
	}
	if decoded["id"] != rec.ItemID || decoded["title"] != "Build failed" {
		t.Fatalf("unexpected inbox_items payload: %v", decoded)
	}

	// Update main delivery outcome.
	t2 := t1.Add(2 * time.Second)
	if err := store.UpdateInboxHTTPIngestMain(ctx, rec.Source, rec.ExternalID, "delivered", "mac-1", "sess-main", "", "", t2); err != nil {
		t.Fatalf("UpdateInboxHTTPIngestMain: %v", err)
	}

	// Duplicate claim with different payload/flag returns original record without overwriting inbox_items.
	dupRec := rec
	dupRec.DeliverToMain = false
	dupRec.MainStatus = "skipped"
	dup, created, err := store.ClaimInboxHTTPIngest(ctx, dupRec, InboxRow{
		ID:        rec.ItemID,
		Data:      []byte(`{"id":"http:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","source":"http","title":"OVERWRITTEN"}`),
		UpdatedAt: t2,
	})
	if err != nil {
		t.Fatalf("ClaimInboxHTTPIngest duplicate: %v", err)
	}
	if created {
		t.Fatalf("expected created=false on duplicate claim")
	}
	if !dup.DeliverToMain || dup.MainStatus != "delivered" || dup.MainMachineID != "mac-1" || dup.MainSessionID != "sess-main" {
		t.Fatalf("duplicate claim lost stored main delivery state: %+v", dup)
	}

	// Different source with same external_id is distinct.
	otherRec := InboxHTTPIngest{
		Source:        "deploy-bot",
		ExternalID:    "run-42",
		ItemID:        "http:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		DeliverToMain: false,
		MainStatus:    "skipped",
		OnceID:        "http-inbox-bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		CreatedAt:     t2,
		UpdatedAt:     t2,
	}
	if _, created, err := store.ClaimInboxHTTPIngest(ctx, otherRec, InboxRow{
		ID:        otherRec.ItemID,
		Data:      []byte(`{"id":"http:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","source":"http","title":"Deployed"}`),
		UpdatedAt: t2,
	}); err != nil || !created {
		t.Fatalf("different source same external_id: created=%v err=%v", created, err)
	}

	// Even if the inbox_items row is later marked done and purged, inbox_http_ingests preserves idempotency across reopen.
	doneAt := t1.Add(-100 * 24 * time.Hour)
	if err := store.PutInboxItem(ctx, rec.ItemID, rawItem, t1, &doneAt); err != nil {
		t.Fatalf("PutInboxItem done: %v", err)
	}
	if _, err := store.PurgeInboxItems(ctx, t1.Add(-90*24*time.Hour)); err != nil {
		t.Fatalf("PurgeInboxItems: %v", err)
	}
	store.Close()

	reopened, err := openSets(ctx, path, db.ManagerSet)
	if err != nil {
		t.Fatalf("reopen DB: %v", err)
	}
	defer reopened.Close()

	saved, err := reopened.GetInboxHTTPIngest(ctx, rec.Source, rec.ExternalID)
	if err != nil || saved == nil {
		t.Fatalf("GetInboxHTTPIngest after reopen: saved=%v err=%v", saved, err)
	}
	if saved.MainStatus != "delivered" || saved.MainSessionID != "sess-main" {
		t.Fatalf("unexpected reopened record: %+v", saved)
	}
	afterPurge, created, err := reopened.ClaimInboxHTTPIngest(ctx, rec, InboxRow{
		ID:        rec.ItemID,
		Data:      rawItem,
		UpdatedAt: t2,
	})
	if err != nil {
		t.Fatalf("claim after purge: %v", err)
	}
	if created {
		t.Fatalf("expected duplicate after item purge, got created=true")
	}
	if afterPurge.ItemID != rec.ItemID {
		t.Fatalf("unexpected item id after purge: %+v", afterPurge)
	}
	// Ensure purged item was NOT re-inserted into inbox_items.
	count := 0
	if err := reopened.InboxItems(ctx, t1.Add(-time.Hour), func(raw []byte) error {
		var row struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &row) == nil && row.ID == rec.ItemID {
			count++
		}
		return nil
	}); err != nil {
		t.Fatalf("InboxItems after reopen: %v", err)
	}
	if count != 0 {
		t.Fatalf("duplicate claim after purge must not re-insert inbox_items row, found %d", count)
	}
}
