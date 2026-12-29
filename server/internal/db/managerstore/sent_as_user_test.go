package managerstore

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

// A row is read back as it was written; empty JSON fields come back as empty objects.
func TestSentAsUserRecord(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 6, 8, 0, 0, 0, time.UTC)
	id, err := d.RecordSentAsUser(ctx, SentAsUser{At: at, Connector: "github", Action: "github_comment",
		Target: json.RawMessage(`{"ref":"example-org/example-repo#12"}`), Text: "Looks good.", Summary: "comment on example-org/example-repo#12",
		Origin:     json.RawMessage(`{"machine_id":"mac","session_id":"s1"}`),
		LetThrough: json.RawMessage(`{"kind":"card","interaction_id":"ix_1"}`)})
	if err != nil || id == 0 {
		t.Fatalf("record: %d %v", id, err)
	}
	if _, err := d.RecordSentAsUser(ctx, SentAsUser{At: at.Add(time.Minute), Connector: "mail", Action: "mail_send"}); err != nil {
		t.Fatal(err)
	}
	rows, err := d.SentAsUsersForArchive(ctx, "github", at, at.Add(time.Hour))
	if err != nil || len(rows) != 1 || rows[0].ID != id {
		t.Fatalf("rows %+v: %v", rows, err)
	}
	empty, err := d.SentAsUsersForArchive(ctx, "mail", at, at.Add(time.Hour))
	if err != nil || len(empty) != 1 {
		t.Fatalf("mail rows %+v: %v", empty, err)
	}
	if string(empty[0].Target) != `{}` || string(empty[0].Origin) != `{}` || string(empty[0].LetThrough) != `{}` {
		t.Fatalf("empty fields: %s %s %s", empty[0].Target, empty[0].Origin, empty[0].LetThrough)
	}
	got := rows[0]
	var target struct{ Ref string }
	_ = json.Unmarshal(got.Target, &target)
	var through map[string]string
	_ = json.Unmarshal(got.LetThrough, &through)
	if !got.At.Equal(at) || got.Text != "Looks good." || got.Summary == "" || target.Ref != "example-org/example-repo#12" ||
		through["kind"] != "card" || through["interaction_id"] != "ix_1" || got.RecalledAt != nil || got.MessageRef != "" {
		t.Fatalf("read back %+v", got)
	}
}

func TestSentAsUsersForArchive(t *testing.T) {
	d, ctx := open(t), context.Background()
	// This local day starts on the previous UTC date. SQL compares instants, not dates.
	since := time.Date(2026, 11, 6, 0, 0, 0, 0, time.FixedZone("archive", 9*60*60))
	until := since.AddDate(0, 0, 1)
	record := func(connector string, at time.Time, text string) int64 {
		t.Helper()
		id, err := d.RecordSentAsUser(ctx, SentAsUser{At: at, Connector: connector, Action: "send",
			Target: json.RawMessage(`{"chat":"thread"}`), Text: text, MessageRef: "ref-" + text})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	record("example", since.Add(-time.Microsecond), "before")
	record("example", until, "until")
	record("other", since, "other connector")
	first := record("example", since.UTC(), "start")
	second := record("example", since.UTC(), "same time")
	last := record("example", until.Add(-time.Microsecond).UTC(), "end")
	// A complete day can contain hundreds of rows.
	const bulkRows = 201
	for i := bulkRows; i > 0; i-- {
		record("example", since.Add(time.Duration(i)*time.Minute), fmt.Sprint(i))
	}
	recalled := until.Add(time.Hour)
	if _, err := d.Exec(ctx, `UPDATE sent_as_user SET recalled_at = $2 WHERE id = $1`, second, recalled); err != nil {
		t.Fatal(err)
	}
	rows, err := d.SentAsUsersForArchive(ctx, "example", since, until)
	if err != nil || len(rows) != bulkRows+3 {
		t.Fatalf("archive: %d rows, %v", len(rows), err)
	}
	if rows[0].ID != first || rows[1].ID != second || rows[len(rows)-1].ID != last {
		t.Fatalf("boundary and tie order: %+v", rows)
	}
	if rows[1].RecalledAt == nil || !rows[1].RecalledAt.Equal(recalled) || rows[1].MessageRef != "ref-same time" ||
		!jsonEqual(t, string(rows[1].Target), `{"chat":"thread"}`) {
		t.Fatalf("lost matching metadata: %+v", rows[1])
	}
	for i, row := range rows {
		if row.Connector != "example" || row.At.Before(since) || !row.At.Before(until) ||
			(i > 0 && row.At.Before(rows[i-1].At)) {
			t.Fatalf("wrong candidate at %d: %+v", i, row)
		}
	}
	for _, bounds := range [][2]time.Time{{since, since}, {until, since}} {
		if rows, err := d.SentAsUsersForArchive(ctx, "example", bounds[0], bounds[1]); err != nil || len(rows) != 0 {
			t.Fatalf("empty interval: %+v %v", rows, err)
		}
	}
	if rows, err := d.SentAsUsersForArchive(ctx, "", since, until); err != nil || len(rows) != 0 {
		t.Fatalf("an empty connector must not read every connector: %+v %v", rows, err)
	}
}

// A prepared query must use both connector and time in its index conditions after pgx starts using a generic plan.
func TestSentAsUsersForArchiveIndexed(t *testing.T) {
	now := time.Now()
	requireIndex(t, open(t), "sent_as_user_connector_at", sentAsUsersForArchiveSQL, "example", now.Add(-time.Hour), now)
}

// Prune deletes what is older than the cut and nothing else.
func TestSentAsUserPrune(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	now := time.Now()
	for _, age := range []time.Duration{100 * 24 * time.Hour, 91 * 24 * time.Hour, 89 * 24 * time.Hour, time.Hour} {
		if _, err := d.RecordSentAsUser(ctx, SentAsUser{At: now.Add(-age), Connector: "github", Action: "github_comment", Text: age.String()}); err != nil {
			t.Fatal(err)
		}
	}
	n, err := d.PruneSentAsUser(ctx, now.Add(-90*24*time.Hour))
	if err != nil || n != 2 {
		t.Fatalf("pruned %d %v", n, err)
	}
	rows, err := d.SentAsUsersForArchive(ctx, "github", now.Add(-100*24*time.Hour), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("left %+v", rows)
	}
}
