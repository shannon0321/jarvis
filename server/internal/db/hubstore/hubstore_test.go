package hubstore

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
)

func TestMain(m *testing.M) { os.Exit(dbtest.Main(m)) }

func openSets(ctx context.Context, path string, sets db.Sets) (*Store, error) {
	raw, err := db.Open(ctx, path, sets)
	if err != nil {
		return nil, err
	}
	return New(raw), nil
}

func attachSets(ctx context.Context, path string, sets db.Sets) (*Store, error) {
	raw, err := db.Attach(ctx, path, sets)
	if err != nil {
		return nil, err
	}
	return New(raw), nil
}

func attachReadOnlySets(ctx context.Context, path string, sets db.Sets) (*Store, error) {
	raw, err := db.AttachReadOnly(ctx, path, sets)
	if err != nil {
		return nil, err
	}
	return New(raw), nil
}

func open(t testing.TB) *Store {
	t.Helper()
	d, err := openSets(t.Context(), dbtest.Path(t), db.HubSet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d
}

func migratedDatabase(t testing.TB, sets db.Sets) string {
	t.Helper()
	path := dbtest.Path(t)
	d, err := db.Open(t.Context(), path, sets)
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
	return path
}

func freshDatabase(t testing.TB) string { return dbtest.Path(t) }

func queryPlan(t testing.TB, d *Store, q string, args ...any) []string {
	t.Helper()
	rows, err := d.Query(t.Context(), "EXPLAIN QUERY PLAN "+q, args...)
	if err != nil {
		t.Fatal(err)
	}
	lines, err := db.CollectRows(rows, func(r db.Row) (string, error) {
		var id, parent, unused int
		var detail string
		err := r.Scan(&id, &parent, &unused, &detail)
		return detail, err
	})
	if err != nil {
		t.Fatal(err)
	}
	return lines
}

func requireIndex(t testing.TB, d *Store, index, q string, args ...any) {
	t.Helper()
	plan := strings.Join(queryPlan(t, d, q, args...), "\n")
	if !strings.Contains(plan, index) {
		t.Fatalf("index %s missing in plan:\n%s", index, plan)
	}
}

func TestDeviceSessions(t *testing.T) {
	d, ctx := open(t), context.Background()
	base := time.Date(2026, 10, 30, 0, 0, 0, 0, time.UTC)
	insert := func(device string, start, end time.Duration, reason string) int64 {
		t.Helper()
		id, err := d.InsertDeviceSession(ctx, DeviceSession{DeviceID: device, ConnectedAt: base.Add(start),
			Source: "192.0.2.0/24", HeartbeatInterval: 20})
		if err != nil {
			t.Fatal(err)
		}
		if reason != "" {
			if err := d.FinishDeviceSession(ctx, id, base.Add(end), reason, 20); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	insert("device-a", -2*time.Hour, -30*time.Minute, "closed")
	a := insert("device-a", 10*time.Minute, 20*time.Minute, "pong_timeout")
	insert("device-a", 25*time.Minute, 30*time.Minute, "hub_stopped")
	insert("device-a", 50*time.Minute, 55*time.Minute, "closed")
	insert("device-a", 52*time.Minute, 58*time.Minute, "error")
	insert("device-b", 0, 0, "")
	history, err := d.DeviceSessions(ctx, "device-a", base, base.Add(time.Hour))
	if err != nil || len(history.Sessions) != 4 || history.Summary.Disconnects != 3 || history.Summary.LongestGapSeconds != 600 {
		t.Fatalf("history = %+v, %v", history, err)
	}
	if s := history.Sessions[0]; s.ID != a || s.Source != "192.0.2.0/24" || s.HeartbeatInterval != 20 || s.Reason != "pong_timeout" {
		t.Fatalf("session = %+v", s)
	}
	// The restart gap is excluded, overlapping sessions stay online, and the trailing gap is included.
	history, err = d.DeviceSessions(ctx, "device-a", base.Add(26*time.Minute), base.Add(time.Hour))
	if err != nil || len(history.Sessions) != 3 || history.Summary.Disconnects != 2 || history.Summary.LongestGapSeconds != 120 {
		t.Fatalf("window history = %+v, %v", history, err)
	}
	live := insert("device-a", 59*time.Minute, 0, "")
	if err := d.UpdateDeviceSessionHeartbeat(ctx, live, 240); err != nil {
		t.Fatal(err)
	}
	history, err = d.DeviceSessions(ctx, "device-a", base.Add(58*time.Minute), base.Add(time.Hour))
	if err != nil || len(history.Sessions) != 2 || history.Summary.Disconnects != 1 || history.Summary.LongestGapSeconds != 60 {
		t.Fatalf("live history = %+v, %v", history, err)
	}
	if s := history.Sessions[1]; s.DisconnectedAt != nil || s.HeartbeatInterval != 240 {
		t.Fatalf("live session = %+v", s)
	}
	if err := d.StopDeviceSessions(ctx, base.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := d.FinishDeviceSession(ctx, live, base.Add(2*time.Hour), "error", 20); err != nil {
		t.Fatal(err)
	}
	history, err = d.DeviceSessions(ctx, "device-a", base.Add(59*time.Minute), base.Add(2*time.Hour))
	if err != nil || len(history.Sessions) != 1 || history.Sessions[0].Reason != "hub_stopped" ||
		history.Sessions[0].HeartbeatInterval != 240 || history.Summary.Disconnects != 0 || history.Summary.LongestGapSeconds != 0 {
		t.Fatalf("recovered history = %+v, %v", history, err)
	}
	old := insert("device-a", -16*24*time.Hour, -15*24*time.Hour, "replaced")
	if err := d.PruneDeviceSessions(ctx, base.Add(-14*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := d.QueryRow(ctx, `SELECT count(*) FROM device_sessions WHERE id = $1`, old).Scan(&count); err != nil || count != 0 {
		t.Fatalf("pruned count = %d, %v", count, err)
	}
	history, err = d.DeviceSessions(ctx, "missing", base, base.Add(time.Hour))
	if err != nil || history.Sessions == nil || len(history.Sessions) != 0 || history.Summary != (DeviceSessionSummary{}) {
		t.Fatalf("empty history = %+v, %v", history, err)
	}
}

func TestClientOps(t *testing.T) {
	d, ctx := open(t), context.Background()
	op := ClientOp{ID: "00000000-0000-4000-8000-000000000001", DeviceID: "device", Kind: "message",
		Target: json.RawMessage(`{"path":"/api/v1/sessions/m/s/messages"}`), Digest: "digest"}
	var wg sync.WaitGroup
	claims := make(chan bool, 8)
	for i := 0; i < cap(claims); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			stored, claimed, err := d.BeginClientOp(ctx, op)
			if err != nil || stored == nil || stored.State != "pending" || stored.Digest != op.Digest {
				t.Errorf("claim = %+v, %v", stored, err)
			}
			claims <- claimed
		}()
	}
	wg.Wait()
	close(claims)
	count := 0
	for claimed := range claims {
		if claimed {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("executors = %d", count)
	}
	result := json.RawMessage(`{"status":201,"body":"eyAib2siOiB0cnVlIH0K"}`)
	if err := d.FinishClientOp(ctx, op.ID, "done", result); err != nil {
		t.Fatal(err)
	}
	if err := d.FinishClientOp(ctx, op.ID, "unknown", nil); err != nil {
		t.Fatal(err)
	}
	op.Digest = "changed"
	stored, claimed, err := d.BeginClientOp(ctx, op)
	if err != nil || claimed || stored.State != "done" || stored.Digest != "digest" {
		t.Fatalf("existing = %+v, claimed = %v, err = %v", stored, claimed, err)
	}
	var saved struct {
		Status int
		Body   []byte
	}
	if err := json.Unmarshal(stored.Result, &saved); err != nil || saved.Status != 201 || string(saved.Body) != "{ \"ok\": true }\n" {
		t.Fatalf("saved result = %s, %v", stored.Result, err)
	}
	op.ID = "00000000-0000-4000-8000-000000000002"
	if _, _, err := d.BeginClientOp(ctx, op); err != nil {
		t.Fatal(err)
	}
	if err := d.RecoverClientOps(ctx); err != nil {
		t.Fatal(err)
	}
	if stored, err := d.ClientOp(ctx, op.ID); err != nil || stored.State != "unknown" {
		t.Fatalf("recovered = %+v, %v", stored, err)
	}
	if _, err := d.Exec(ctx, `UPDATE client_ops SET created_at = persona_shift(persona_now(),-2678400) WHERE id = $1`, op.ID); err != nil {
		t.Fatal(err)
	}
	if err := d.CleanupClientOps(ctx, time.Now().AddDate(0, 0, -30)); err != nil {
		t.Fatal(err)
	}
	if stored, err := d.ClientOp(ctx, op.ID); err != nil || stored != nil {
		t.Fatalf("expired = %+v, %v", stored, err)
	}
	if stored, err := d.ClientOp(ctx, "00000000-0000-4000-8000-000000000001"); err != nil || stored == nil {
		t.Fatalf("recent receipt removed: %+v, %v", stored, err)
	}
}

func jsonEqual(t *testing.T, a, b string) bool {
	t.Helper()
	var x, y any
	if err := json.Unmarshal([]byte(a), &x); err != nil {
		t.Fatalf("unmarshal %s: %v", a, err)
	}
	if err := json.Unmarshal([]byte(b), &y); err != nil {
		t.Fatalf("unmarshal %s: %v", b, err)
	}
	return fmt.Sprint(x) == fmt.Sprint(y)
}

func TestPendingClientOpsIndexed(t *testing.T) {
	requireIndex(t, open(t), "client_ops_pending", recoverClientOpsSQL)
}

func TestDeviceTokens(t *testing.T) {
	d, ctx := open(t), context.Background()
	if _, err := d.Exec(ctx, `DELETE FROM device_tokens`); err != nil {
		t.Fatal(err)
	}
	if err := d.CreateDeviceToken(ctx, DeviceToken{ID: "dt1", Name: "iPhone", Kind: "phone", Role: "full"}, "h1"); err != nil {
		t.Fatal(err)
	}
	_ = d.CreateDeviceToken(ctx, DeviceToken{ID: "dt2", Name: "Watch", Kind: "watch", Role: "answer"}, "h2")
	got, err := d.DeviceTokenByHash(ctx, "h2")
	if err != nil || got == nil || got.ID != "dt2" || got.Role != "answer" {
		t.Fatalf("%+v %v", got, err)
	}
	_ = d.TouchDeviceToken(ctx, "dt2")
	if ok, err := d.RevokeDeviceToken(ctx, "dt2"); !ok || err != nil {
		t.Fatalf("revoke %v %v", ok, err)
	}
	if ok, _ := d.RevokeDeviceToken(ctx, "dt2"); ok {
		t.Fatal("revoked twice")
	}
	if got, _ := d.DeviceTokenByHash(ctx, "h2"); got != nil {
		t.Fatal("a revoked token still works")
	}
	list, _ := d.DeviceTokens(ctx)
	if len(list) != 2 || list[0].ID != "dt1" || list[1].RevokedAt == nil || list[1].LastSeen == nil {
		t.Fatalf("%+v", list)
	}
}

func TestSentMessages(t *testing.T) {
	d, ctx := open(t), context.Background()
	if st, err := d.ClaimSend(ctx, "m1", "box", "s1"); err != nil || st != "" {
		t.Fatalf("new id: %q %v", st, err)
	}
	if st, _ := d.ClaimSend(ctx, "m1", "box", "s1"); st != "sending" {
		t.Fatalf("claimed again while sending: %q", st)
	}
	if err := d.SettleSend(ctx, "m1", "delivered"); err != nil {
		t.Fatal(err)
	}
	if st, _ := d.ClaimSend(ctx, "m1", "box", "s1"); st != "delivered" {
		t.Fatalf("after delivery: %q", st)
	}
	_ = d.SettleSend(ctx, "m1", "") // refused: forgotten, the retry sends
	if st, _ := d.ClaimSend(ctx, "m1", "box", "s1"); st != "" {
		t.Fatalf("after forgetting: %q", st)
	}
	_, _ = d.Exec(ctx, `UPDATE sent_messages SET created_at = persona_shift(persona_now(),-172800)`)
	if st, _ := d.ClaimSend(ctx, "m1", "box", "s1"); st != "sending" {
		t.Fatalf("an old unacknowledged operation must not execute again: %q", st)
	}
}
