package db

import (
	"testing"
	"time"
)

func TestSQLiteTimestampsPreserveNanosecondsAcrossTimezoneAndOrdering(t *testing.T) {
	d := open(t)
	ctx := t.Context()
	if _, err := d.Exec(ctx, `CREATE TABLE time_fixture (moment TEXT NOT NULL PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 1, 22, 13, 2, 123456000, time.FixedZone("test", 19800))
	for _, moment := range []time.Time{start.Add(time.Nanosecond), start, start.Add(-time.Nanosecond)} {
		if _, err := d.Exec(ctx, `INSERT INTO time_fixture VALUES ($1)`, moment); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := d.Query(ctx, `SELECT moment FROM time_fixture WHERE moment >= $1 ORDER BY moment`, start)
	if err != nil {
		t.Fatal(err)
	}
	got, err := CollectRows(rows, RowTo[time.Time])
	if err != nil || len(got) != 2 || got[0] != start.UTC() || got[1] != start.Add(time.Nanosecond).UTC() {
		t.Fatalf("timestamp round trip and cursor: %v %v", got, err)
	}
}
