package managerstore

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/proto"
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
	d, err := openSets(t.Context(), dbtest.Path(t), db.ManagerSet)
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

func TestNodeSessions(t *testing.T) {
	d, ctx := open(t), context.Background()
	start := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	_ = d.PutNodeSession(ctx, "server", "s1", NodeSession{Launcher: "cc_ds", Cwd: "/x", StartedAt: start})
	_ = d.PutNodeSession(ctx, "server", "s1", NodeSession{Pane: "w1:p2", Launcher: "cc_ds", Cwd: "/x", StartedAt: start})
	_ = d.PutNodeSession(ctx, "mac", "s2", NodeSession{Launcher: "ccc"})
	got, err := d.NodeSessions(ctx, "server")
	if err != nil || len(got) != 1 || got["s1"].Pane != "w1:p2" || !got["s1"].StartedAt.Equal(start) || len(got["s1"].Tasks) != 0 {
		t.Fatalf("sessions = %+v, %v", got, err)
	}
	_ = d.PutNodeSession(ctx, "server", "s1", NodeSession{Launcher: "cc_ds", Cwd: "/x", StartedAt: start, Tasks: []string{"tail log", "sleep"}})
	if got, _ = d.NodeSessions(ctx, "server"); len(got["s1"].Tasks) != 2 || got["s1"].Tasks[0] != "tail log" {
		t.Fatalf("tasks = %v", got["s1"].Tasks)
	}
}

// Origin is authorization state needed by node-owned recovery before the manager can re-attest a continuation.
// Keep it in the existing node_model JSON through a real write/read cycle; no schema migration is involved.
func TestNodeSessionOriginRoundTrip(t *testing.T) {
	d, ctx := open(t), context.Background()
	if err := d.PutNodeSession(ctx, "server", "inbox-recovery", NodeSession{Launcher: "claude", Cwd: "/x", Origin: "inbox", OriginKnown: true}); err != nil {
		t.Fatal(err)
	}
	if err := d.PutNodeSession(ctx, "server", "ordinary", NodeSession{Launcher: "claude", Cwd: "/x", OriginKnown: true}); err != nil {
		t.Fatal(err)
	}
	if err := d.PutNodeSession(ctx, "server", "legacy", NodeSession{Launcher: "claude", Cwd: "/x"}); err != nil {
		t.Fatal(err)
	}
	got, err := d.NodeSessions(ctx, "server")
	if err != nil {
		t.Fatal(err)
	}
	if got["inbox-recovery"].Origin != "inbox" || !got["inbox-recovery"].OriginKnown {
		t.Fatalf("reloaded Inbox origin decision=%+v, want known inbox", got["inbox-recovery"])
	}
	if got["ordinary"].Origin != "" || !got["ordinary"].OriginKnown {
		t.Fatalf("reloaded ordinary origin decision=%+v, want explicitly known", got["ordinary"])
	}
	if got["legacy"].OriginKnown {
		t.Fatal("pre-upgrade record without an origin decision became known")
	}
}

// state.load reaches node_sessions through node_sessions_started, so it reads only the 60-day window instead of every
// session the machine ever had, both planned for its machine and as the generic plan a cached statement may switch to.
func TestNodeSessionsStartedIndexed(t *testing.T) {
	requireIndex(t, open(t), "node_sessions_started", nodeSessionsSQL, "example")
}

// A guest conversation keeps its tools and kind across a node's restart (state.put, then state.load): a meeting's
// room resumed after it still runs as a room.
func TestNodeSessionsGuest(t *testing.T) {
	d, ctx := open(t), context.Background()
	room := NodeSession{Launcher: "claude", Cwd: "/home/me/.persona/guest-meeting/r1", Guest: []string{"meeting_lines", "meeting_earlier"}, GuestKind: "meeting"}
	if err := d.PutNodeSession(ctx, "server", "room", room); err != nil {
		t.Fatal(err)
	}
	if err := d.PutNodeSession(ctx, "server", "plain", NodeSession{Launcher: "claude", Cwd: "/x"}); err != nil {
		t.Fatal(err)
	}
	got, err := d.NodeSessions(ctx, "server")
	if err != nil {
		t.Fatal(err)
	}
	if r := got["room"]; !slices.Equal(r.Guest, room.Guest) || r.GuestKind != "meeting" {
		t.Fatalf("room = %+v", r)
	}
	if p := got["plain"]; p.Guest != nil || p.GuestKind != "" {
		t.Fatalf("plain = %+v", p)
	}
}

// A session without its node_model settings row still loads, with the model fields empty.
func TestNodeSessionsModelRow(t *testing.T) {
	d, ctx := open(t), context.Background()
	with := NodeSession{Launcher: "claude", Cwd: "/x", Model: "m", ModelFingerprint: "fp", ModelEffort: "high", AppMode: "plan", AppEffort: "low"}
	if err := d.PutNodeSession(ctx, "server", "with", with); err != nil {
		t.Fatal(err)
	}
	if err := d.PutNodeSession(ctx, "server", "without", NodeSession{Launcher: "claude", Model: "gone"}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(ctx, `DELETE FROM settings WHERE key = 'node_model.server.without'`); err != nil {
		t.Fatal(err)
	}
	got, err := d.NodeSessions(ctx, "server")
	if err != nil {
		t.Fatal(err)
	}
	w := got["with"]
	if w.Model != "m" || w.ModelFingerprint != "fp" || w.ModelEffort != "high" || w.AppMode != "plan" || w.AppEffort != "low" || w.Launcher != "claude" {
		t.Fatalf("with = %+v", w)
	}
	wo, ok := got["without"]
	if !ok || wo.Launcher != "claude" || wo.Model != "" || wo.ModelFingerprint != "" || wo.ModelEffort != "" || wo.AppMode != "" || wo.AppEffort != "" {
		t.Fatalf("without = %+v, %v", wo, ok)
	}
}

// NodeSessions reaches each session's node_model row through settings_pkey, planned for its machine and as the
// generic plan a cached statement may switch to. settings keeps a row for every session ever started, so a plan that
// joins on the computed key and hashes the whole table instead must not come back.
func TestNodeSessionsSettingsLookup(t *testing.T) {
	requireIndex(t, open(t), "sqlite_autoindex_settings_1", nodeSessionsSQL, "example")
}

// An ask_user that let go of its turn (assistant/ask_release.go, #7392) is marked resumable while it is pending: a
// restart then keeps it, as it keeps one asked with wait false. One that ended or never was is not marked.
func TestMarkInteractionResumableKeepsTheCardAcrossARestart(t *testing.T) {
	d, ctx := open(t), context.Background()
	at := time.Now()
	for _, id := range []string{"ixheld", "ixended", "ixkept"} {
		if err := d.InsertInteraction(ctx, proto.Interaction{ID: id, MachineID: "server", SessionID: "s", Kind: proto.IxQuestion,
			ToolName: "ask_user", CreatedAt: at, ExpiresAt: at.Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.FinishInteraction(ctx, "ixended", "resolved", &proto.Resolution{Answers: map[string]string{"q": "a"}}); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"ixheld": true, "ixended": false, "nope": false} {
		if ok, err := d.MarkInteractionResumable(ctx, id); err != nil || ok != want {
			t.Fatalf("mark %s: %v, %v; want %v", id, ok, err, want)
		}
	}
	kept, cancelled, err := d.ExpireStaleInteractions(ctx)
	if err != nil || len(kept) != 1 || kept[0].ID != "ixheld" || !kept[0].Resumable || kept[0].ToolName != "ask_user" ||
		len(kept[0].Questions) != 0 {
		t.Fatalf("kept %+v, %v", kept, err)
	}
	if !slices.Equal(cancelled, []string{"ixkept"}) {
		t.Fatalf("cancelled %v: only the one never marked", cancelled)
	}
}

func TestInteractions(t *testing.T) {
	d, ctx := open(t), context.Background()
	ix := proto.Interaction{ID: "ix1", MachineID: "server", SessionID: "s", Kind: proto.IxQuestion, CreatedAt: time.Now()}
	_ = d.InsertInteraction(ctx, ix)
	_ = d.InsertInteraction(ctx, proto.Interaction{ID: "ix2", MachineID: "server", SessionID: "s", Kind: proto.IxPlan, CreatedAt: time.Now()})
	yes := true
	if err := d.FinishInteraction(ctx, "ix1", "resolved", &proto.Resolution{Approve: &yes}); err != nil {
		t.Fatal(err)
	}
	_ = d.FinishInteraction(ctx, "ix1", "expired", nil) // first outcome wins
	// A hook may still claim a resumable one after a restart, unless it expired.
	_ = d.InsertInteraction(ctx, proto.Interaction{ID: "ix3", MachineID: "server", SessionID: "s", Kind: proto.IxPermission,
		CreatedAt: time.Now(), ExpiresAt: time.Now().Add(time.Hour), Resumable: true})
	_ = d.InsertInteraction(ctx, proto.Interaction{ID: "ix4", MachineID: "server", SessionID: "s", Kind: proto.IxPermission,
		CreatedAt: time.Now(), ExpiresAt: time.Now().Add(-time.Minute), Resumable: true})
	// The manager's card about a turn stays pending: it puts it back up from session_work.
	_, _ = d.Exec(ctx, `DELETE FROM session_work`)
	_ = d.InsertInteraction(ctx, proto.Interaction{ID: "work_1", MachineID: "server", SessionID: "s", Kind: proto.IxQuestion, CreatedAt: time.Now()})
	if err := d.PutSessionWork(ctx, SessionWork{MachineID: "server", SessionID: "s", TurnAt: time.Now().UTC(), InteractionID: "work_1",
		Work: proto.WorkState{Phase: proto.WorkBlocked, On: proto.WaitUser, InteractionID: "work_1"}}); err != nil {
		t.Fatal(err)
	}
	kept, cancelled, err := d.ExpireStaleInteractions(ctx)
	if err != nil || len(kept) != 1 || kept[0].ID != "ix3" || !kept[0].Resumable {
		t.Fatalf("kept %+v, %v", kept, err)
	}
	// The ones it cancelled come back by id: the apps are told they are over (#4568).
	if slices.Sort(cancelled); !slices.Equal(cancelled, []string{"ix2", "ix4"}) {
		t.Fatalf("cancelled %v", cancelled)
	}
	recs, err := d.Interactions(ctx, "server", "s", 10)
	if err != nil || len(recs) != 5 {
		t.Fatalf("records = %+v, %v", recs, err)
	}
	status := map[string]string{}
	for _, r := range recs {
		status[r.Interaction.ID] = r.Status
	}
	if status["ix1"] != "resolved" || status["ix2"] != "cancelled" || status["ix3"] != "pending" || status["ix4"] != "cancelled" ||
		status["work_1"] != "pending" {
		t.Fatalf("status = %v", status)
	}
	if st, res, err := d.InteractionOutcome(ctx, "ix1"); err != nil || st != "resolved" || res == nil || res.Approve == nil || !*res.Approve {
		t.Fatalf("outcome ix1 %q %+v %v", st, res, err)
	}
	if st, res, err := d.InteractionOutcome(ctx, "nope"); err != nil || st != "" || res != nil {
		t.Fatalf("outcome of a missing one %q %+v %v", st, res, err)
	}
	if rec, err := d.InteractionRecord(ctx, "ix1"); err != nil || rec == nil || rec.Interaction.ID != "ix1" || rec.Status != "resolved" ||
		rec.Resolution == nil || rec.ResolvedAt == nil {
		t.Fatalf("record ix1 %+v %v", rec, err)
	}
	if rec, err := d.InteractionRecord(ctx, "ix3"); err != nil || rec == nil || rec.Status != "pending" || rec.Resolution != nil {
		t.Fatalf("record ix3 %+v %v", rec, err)
	}
	if rec, err := d.InteractionRecord(ctx, "nope"); err != nil || rec != nil {
		t.Fatalf("record of a missing one %+v %v", rec, err)
	}
}

func TestLoopInteractionRestart(t *testing.T) {
	d, ctx := open(t), context.Background()
	for _, id := range []string{"tool_loop_kept", "tool_loop_orphan", "tool_loop_expiring"} {
		if err := d.InsertInteraction(ctx, proto.Interaction{ID: id, MachineID: "box", SessionID: "session", Kind: proto.IxQuestion, CreatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.PutSetting(ctx, "agents.tool_loops", []any{map[string]any{"card": map[string]any{"id": "tool_loop_kept"}}, map[string]any{"expired_id": "tool_loop_expiring"}, map[string]any{"silenced": true}}); err != nil {
		t.Fatal(err)
	}
	defer func() {
		var value any
		_, _ = d.TakeSetting(ctx, "agents.tool_loops", &value)
	}()
	if _, _, err := d.ExpireStaleInteractions(ctx); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"tool_loop_kept": "pending", "tool_loop_expiring": "pending", "tool_loop_orphan": "cancelled"} {
		if status, _, err := d.InteractionOutcome(ctx, id); err != nil || status != want {
			t.Fatalf("%s status = %s, %v; want %s", id, status, err, want)
		}
	}
	if err := d.FinishInteraction(ctx, "tool_loop_expiring", "expired", nil); err != nil {
		t.Fatal(err)
	}
	if status, _, err := d.InteractionOutcome(ctx, "tool_loop_expiring"); err != nil || status != "expired" {
		t.Fatalf("restored expiry status = %s, %v", status, err)
	}
}

func TestResolvedAssistantQuestionKeepsItsReleaseState(t *testing.T) {
	d, ctx := open(t), t.Context()
	ix := proto.Interaction{ID: "ix_native_question", MachineID: "m1", SessionID: "s1", Kind: proto.IxQuestion,
		ToolName: "request_user_input", AssistantQuestion: proto.QuestionWaiting, CreatedAt: time.Now().UTC()}
	if err := d.InsertInteraction(ctx, ix); err != nil {
		t.Fatal(err)
	}
	if kept, err := d.MarkInteractionResumable(ctx, ix.ID); err != nil || !kept {
		t.Fatalf("question release: %t, %v", kept, err)
	}
	if err := d.FinishInteraction(ctx, ix.ID, "resolved", &proto.Resolution{Answers: map[string]string{"Where?": "Outside"}}); err != nil {
		t.Fatal(err)
	}
	if err := d.MarkInteractionQuestionLater(ctx, ix.ID); err != nil {
		t.Fatal(err)
	}
	kept, err := d.InteractionRecord(ctx, ix.ID)
	if err != nil || kept == nil || kept.Status != "resolved" || !kept.Interaction.AskedWithoutWaiting() ||
		kept.Resolution == nil || kept.Resolution.Answers["Where?"] != "Outside" {
		t.Fatalf("question record: %+v, %v", kept, err)
	}
}

// The startup lookup of pending interactions can use the partial index instead of scanning every past interaction.
func TestPendingInteractionsIndexed(t *testing.T) {
	d := open(t)
	requireIndex(t, d, "interactions_pending", resumablePendingSQL)
	requireIndex(t, d, "interactions_pending", cancelPendingSQL, []string{})
}

// Each combination of filters returns the same rows the single OR statement did: newest first, limited, and a
// session alone matches that session id on every machine.
// LateAnswer records answers given after a card expired: one question at a time, added up, the status kept; a card
// that did not expire is never written over, nor is the expiry's own dismissal kept beside an answer.
func TestLateAnswer(t *testing.T) {
	d, ctx := open(t), context.Background()
	at := time.Now().UTC()
	for _, id := range []string{"ix_expired", "ix_pending"} {
		if err := d.InsertInteraction(ctx, proto.Interaction{ID: id, MachineID: "m1", SessionID: "s1", Kind: proto.IxQuestion, CreatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.FinishInteraction(ctx, "ix_expired", "expired", &proto.Resolution{Dismiss: true, Reason: proto.DismissedExpired}); err != nil {
		t.Fatal(err)
	}
	for _, a := range []map[string]string{{"Q1": "A"}, {"Q2": "B"}} {
		if ok, err := d.LateAnswer(ctx, "ix_expired", a, "", ""); err != nil || !ok {
			t.Fatalf("late answer %v: %v %v", a, ok, err)
		}
	}
	status, res, err := d.InteractionOutcome(ctx, "ix_expired")
	if err != nil || status != "expired" || res == nil || !res.Late || res.Dismiss || res.Reason != "" || res.AnsweredBy != "" ||
		res.Answers["Q1"] != "A" || res.Answers["Q2"] != "B" {
		t.Fatalf("expired card: %s %+v %v", status, res, err)
	}
	if ok, err := d.LateAnswer(ctx, "ix_expired", map[string]string{"Q1": "C"}, proto.AnsweredByDefault, "deadline"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if _, res, _ := d.InteractionOutcome(ctx, "ix_expired"); res.AnsweredBy != proto.AnsweredByDefault || res.Reason != "deadline" || res.Answers["Q1"] != "C" || res.Answers["Q2"] != "B" {
		t.Fatalf("default: %+v", res)
	}
	if ok, err := d.LateAnswer(ctx, "ix_pending", map[string]string{"Q1": "A"}, "", ""); err != nil || ok {
		t.Fatalf("pending card written: %v %v", ok, err)
	}
	if status, res, _ := d.InteractionOutcome(ctx, "ix_pending"); status != "pending" || res != nil {
		t.Fatalf("pending card: %s %+v", status, res)
	}
}

func TestInteractionsFilters(t *testing.T) {
	d, ctx := open(t), context.Background()
	base := time.Now().Add(-time.Hour).UTC()
	type row struct{ id, machine, session string }
	var all []row // newest first
	for i := 11; i >= 0; i-- {
		r := row{fmt.Sprintf("ix%02d", i), []string{"m1", "m2"}[i%2], []string{"s1", "s2", "s3"}[i%3]}
		all = append(all, r)
		if err := d.InsertInteraction(ctx, proto.Interaction{ID: r.id, MachineID: r.machine, SessionID: r.session,
			Kind: proto.IxQuestion, CreatedAt: base.Add(time.Duration(i) * time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		machine, session string
		limit            int
	}{{"", "", 0}, {"", "", 3}, {"m1", "", 0}, {"m2", "", 2}, {"", "s1", 0}, {"m1", "s1", 0}, {"m2", "s1", 1}, {"m1", "nope", 0}} {
		var want []string
		for _, r := range all {
			if (c.machine == "" || r.machine == c.machine) && (c.session == "" || r.session == c.session) &&
				(c.limit == 0 || len(want) < c.limit) {
				want = append(want, r.id)
			}
		}
		// Past five runs, so a cached statement is on its generic plan by the last ones.
		for range 7 {
			recs, err := d.Interactions(ctx, c.machine, c.session, c.limit)
			if err != nil {
				t.Fatal(err)
			}
			got := make([]string, len(recs))
			for i, r := range recs {
				got[i] = r.Interaction.ID
			}
			if strings.Join(got, ",") != strings.Join(want, ",") {
				t.Fatalf("Interactions(%q, %q, %d) = %v, want %v", c.machine, c.session, c.limit, got, want)
			}
		}
	}
}

// InteractionsPage pages the history back by time: since, kind and a cursor of (created_at, id), so rows of the same
// time are neither skipped nor read twice across pages, and a full page names the next one's cursor.
func TestInteractionsPage(t *testing.T) {
	d, ctx := open(t), context.Background()
	base := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	for i := range 9 {
		kind := proto.IxQuestion
		if i == 4 {
			kind = proto.IxPermission
		}
		at := base.Add(time.Duration(i/3) * time.Minute) // three rows each minute
		if err := d.InsertInteraction(ctx, proto.Interaction{ID: fmt.Sprintf("ix%d", i), MachineID: "m1", SessionID: "s1",
			Kind: kind, CreatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	var pages []string
	q := InteractionQuery{Kind: proto.IxQuestion, Since: base, Limit: 3}
	for range 10 {
		page, err := d.InteractionsPage(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, r := range page.Records {
			ids = append(ids, r.Interaction.ID)
		}
		pages = append(pages, strings.Join(ids, ","))
		if page.NextBefore == nil {
			break
		}
		q.Before, q.BeforeID = *page.NextBefore, page.NextBeforeID
	}
	if got := strings.Join(pages, " | "); got != "ix8,ix7,ix6 | ix5,ix3,ix2 | ix1,ix0" {
		t.Fatalf("pages %q", got)
	}
	// since leaves the older rows out; before without an id is strictly before; no filter is every row.
	for _, c := range []struct {
		q    InteractionQuery
		want string
	}{
		{InteractionQuery{Since: base.Add(2 * time.Minute)}, "ix8,ix7,ix6"},
		{InteractionQuery{Before: base.Add(time.Minute), Machine: "m1", Session: "s1"}, "ix2,ix1,ix0"},
		{InteractionQuery{Kind: proto.IxPermission}, "ix4"},
		{InteractionQuery{Session: "nope", Since: base}, ""},
	} {
		page, err := d.InteractionsPage(ctx, c.q)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, r := range page.Records {
			ids = append(ids, r.Interaction.ID)
		}
		if got := strings.Join(ids, ","); got != c.want || page.NextBefore != nil {
			t.Errorf("%+v: %s (next %v), want %s", c.q, got, page.NextBefore, c.want)
		}
	}
}

// The cached history statements stay on an index under a generic plan too, which Postgres switches a cached
// statement to: neither scans the table, and machine+session does not walk interactions_created past the rows it skips.
func TestInteractionsHistoryIndexed(t *testing.T) {
	d := open(t)
	requireIndex(t, d, "interactions_created", interactionsSQL, 100)
	requireIndex(t, d, "interactions_session", interactionsMachineSessionSQL, "machine", "session", 100)
}

// The machine-only and session-only history statements go as unnamed statements, planned for each call with their
// values: a cached one would settle on a generic plan that walks every row for a quiet machine or session.

func TestSessionViews(t *testing.T) {
	d, ctx := open(t), context.Background()
	_, _ = d.Exec(ctx, `DELETE FROM session_views`)
	t1 := time.Now().Add(-time.Minute).UTC().Truncate(time.Millisecond)
	_ = d.MarkSeen(ctx, "server", "s", SessionView{SeenAt: t1, Seq: 27, History: "a"})
	_ = d.MarkSeen(ctx, "server", "s", SessionView{SeenAt: t1.Add(-time.Hour), Seq: 44}) // older view never moves it back
	got, err := d.SeenTimes(ctx)
	if err != nil || got[[2]string{"server", "s"}] != (SessionView{SeenAt: t1, Seq: 27, History: "a"}) {
		t.Fatalf("seen = %v, %v", got, err)
	}
}

func TestSessionCompletionKeepsItsIndependentReadCursor(t *testing.T) {
	d, ctx := open(t), context.Background()
	key := [2]string{"server", "foreground-completion"}
	first := time.Now().UTC().Add(-31 * 24 * time.Hour).Truncate(time.Microsecond)
	second := first.Add(time.Microsecond)
	if err := d.RecordSessionCompletion(ctx, key[0], key[1], first); err != nil {
		t.Fatal(err)
	}
	if err := d.MarkSeen(ctx, key[0], key[1], SessionView{SeenAt: first, Seq: 21, History: "b"}); err != nil {
		t.Fatal(err)
	}
	for _, at := range []time.Time{second, first} {
		if err := d.RecordSessionCompletion(ctx, key[0], key[1], at); err != nil {
			t.Fatal(err)
		}
	}
	got, err := d.SessionCompletions(ctx)
	if err != nil || got[key].Seq != 21 || got[key].History != "b" || !got[key].SeenAt.Equal(first) || !got[key].CompletedAt.Equal(second) {
		t.Fatalf("completion = %+v, %v", got[key], err)
	}
}

// The 30-day seen load uses session_views_seen instead of scanning every session ever viewed.
func TestSeenTimesIndexed(t *testing.T) {
	requireIndex(t, open(t), "session_views_seen", seenTimesSQL)
}

func TestInboxItems(t *testing.T) {
	d, ctx := open(t), context.Background()
	now := time.Now()
	old := now.Add(-10 * 24 * time.Hour)
	if err := d.PutInboxItem(ctx, "a", []byte(`{"id":"a"}`), now, nil); err != nil {
		t.Fatal(err)
	}
	if err := d.PutInboxItem(ctx, "a", []byte(`{"id":"a","count":2}`), now, &now); err != nil { // update
		t.Fatal(err)
	}
	if err := d.PutInboxItem(ctx, "old", []byte(`{"id":"old"}`), old, &old); err != nil {
		t.Fatal(err)
	}
	rows, err := inboxData(d, now.Add(-8*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want the old done item left out", len(rows))
	}
	var it struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal(rows[0], &it); err != nil || it.Count != 2 {
		t.Fatalf("row = %s", rows[0])
	}
	// Deleted for good: a source taken back.
	_ = d.PutInboxItem(ctx, "imessage:1", []byte(`{"id":"imessage:1","source":"imessage"}`), now, nil)
	if gone, err := d.DeleteInboxSource(ctx, "imessage", nil); err != nil || len(gone) != 1 || gone[0] != "imessage:1" {
		t.Fatalf("delete the source: %v %v", gone, err)
	}
	if rows, _ := inboxData(d, now.Add(-8*24*time.Hour)); len(rows) != 1 {
		t.Fatalf("rows after delete = %d", len(rows))
	}
}

func TestMachineMetrics(t *testing.T) {
	d, ctx := open(t), context.Background()
	if err := d.PutMachineSystem(ctx, "m1", proto.System{OS: "darwin", Distro: "macos", Cores: 8}); err != nil {
		t.Fatal(err)
	}
	if err := d.PutMachineSystem(ctx, "m1", proto.System{OS: "darwin", Distro: "macos", Cores: 10}); err != nil {
		t.Fatal(err)
	}
	if sys, err := d.MachineSystems(ctx); err != nil || sys["m1"].Cores != 10 {
		t.Fatalf("systems = %+v, %v", sys, err)
	}

	// Two hours of samples every 10 s, CPU = the minute's index (so a minute's average is exact), with a 10-minute
	// hole and a sample without CPU.
	base := time.Date(2026, 10, 30, 8, 0, 0, 0, time.UTC)
	f := func(v float64) *float64 { return &v }
	for i := 0; i < 720; i++ {
		ts := base.Add(time.Duration(i) * 10 * time.Second)
		if ts.Sub(base) >= 30*time.Minute && ts.Sub(base) < 40*time.Minute {
			continue
		}
		s := proto.MetricSample{T: ts.Unix(), CPU: f(float64(i / 6)), Load: f(1), MemUsed: 100, MemTotal: 1000,
			NetRx: f(float64(10 * (i % 6))), DiskUsed: 5, DiskTotal: 50}
		if i == 6 {
			s.CPU = nil
		}
		if err := d.InsertMetric(ctx, "m1", s); err != nil {
			t.Fatal(err)
		}
	}
	_ = d.InsertMetric(ctx, "m2", proto.MetricSample{T: base.Unix(), CPU: f(99), MemTotal: 1})

	// Roll up everything before 1:00:30 → only whole minutes before 1:00 move: 60 minutes minus the hole.
	n, err := d.RollupMetrics(ctx, base.Add(time.Hour+30*time.Second))
	if err != nil || n != 51 { // 50 minutes of m1, 1 of m2
		t.Fatalf("rolled %d, %v", n, err)
	}
	if n, _ := d.RollupMetrics(ctx, base.Add(time.Hour+30*time.Second)); n != 0 {
		t.Fatalf("rolled again: %d", n)
	}
	var raw, rolled int
	_ = d.QueryRow(ctx, `SELECT count(*) FILTER (WHERE step = 10), count(*) FILTER (WHERE step = 60) FROM machine_metrics WHERE machine_id = 'm1'`).Scan(&raw, &rolled)
	if raw != 360 || rolled != 50 {
		t.Fatalf("raw %d rolled %d", raw, rolled)
	}

	// By minute over the whole two hours: rolled-up and raw minutes read the same.
	series, err := d.MetricSeries(ctx, []string{"m1"}, base, base.Add(2*time.Hour), 60)
	if err != nil {
		t.Fatal(err)
	}
	m1 := series["m1"]
	if len(m1) != 110 || len(series) != 1 {
		t.Fatalf("%d points, %d machines", len(m1), len(series))
	}
	if *m1[0].CPU != 0 || *m1[5].CPU != 5 || *m1[100].CPU != 110 || *m1[0].Rx != 25 || *m1[0].Mem != 100 {
		t.Fatalf("points %+v %+v %+v", m1[0], m1[5], m1[100])
	}
	if m1[1].T-m1[0].T != 60 || m1[30].T != base.Add(40*time.Minute).Unix() {
		t.Fatalf("times %d %d (the hole has no points)", m1[0].T, m1[30].T)
	}
	if *m1[1].CPU != 1 { // minute 1 had one sample without CPU: the average of the other five
		t.Fatalf("minute 1 cpu = %v", *m1[1].CPU)
	}
	// nil means every machine; a list leaves the others out, and an empty one matches none.
	all, err := d.MetricSeries(ctx, nil, base, base.Add(2*time.Hour), 60)
	if err != nil || len(all) != 2 || len(all["m1"]) != 110 || len(all["m2"]) != 1 || *all["m2"][0].CPU != 99 {
		t.Fatalf("all machines: %d machines, m1 %d points, m2 %+v, %v", len(all), len(all["m1"]), all["m2"], err)
	}
	only, err := d.MetricSeries(ctx, []string{"m2", "m9"}, base, base.Add(2*time.Hour), 60)
	if err != nil || len(only) != 1 || len(only["m2"]) != 1 {
		t.Fatalf("m2 only: %+v, %v", only, err)
	}
	if none, err := d.MetricSeries(ctx, []string{}, base, base.Add(2*time.Hour), 60); err != nil || len(none) != 0 {
		t.Fatalf("no machines: %+v, %v", none, err)
	}
	// Raw over the last hour: one point a sample.
	series, _ = d.MetricSeries(ctx, nil, base.Add(time.Hour), base.Add(2*time.Hour), 10)
	if len(series["m1"]) != 360 {
		t.Fatalf("raw points %d", len(series["m1"]))
	}

	if n, err := d.PruneMetrics(ctx, base.Add(30*time.Minute)); err != nil || n != 31 {
		t.Fatalf("pruned %d, %v", n, err)
	}
}

// The per-minute rollup finds the raw rows through machine_metrics_raw instead of scanning all 24 hours of rows, both
// planned for its values and as the generic plan a cached statement may switch to.
func TestRollupMetricsIndexed(t *testing.T) {
	requireIndex(t, open(t), "machine_metrics_raw", rollupMetricsSQL, time.Now().Unix(), RolledMetricStep)
}

// A machine's chart seeks machine_metrics_pkey by machine and time, both planned for its values and as the generic
// plan a cached statement switches to, instead of reading every machine's rows in the range and filtering them.
func TestMetricSeriesIndexed(t *testing.T) {
	requireIndex(t, open(t), "sqlite_autoindex_machine_metrics_1", metricSeriesMachinesSQL, int64(0), int64(3600), 60, []string{"machine"})
}

// Where a sent message landed (node/echo.go): kept with the send, a found line not replaced by a late "expected"
// record, handed back per machine for a day.
func TestSentEcho(t *testing.T) {
	d, ctx := open(t), context.Background()
	for _, id := range []string{"m1", "m2", "m3"} {
		if _, err := d.Exec(ctx, `INSERT INTO sent_messages (client_msg_id, machine_id, session_id, state) VALUES ($1, 'box', 's1', 'sending')`, id); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = d.Exec(ctx, `INSERT INTO sent_messages (client_msg_id, machine_id, session_id, state) VALUES ('o1', 'other', 's9', 'sending')`)
	expected := json.RawMessage(`{"session_id":"s1","client_msg_id":"m1","text":"hi","after_seq":3}`)
	found := json.RawMessage(`{"session_id":"s1","client_msg_id":"m1","text":"hi","after_seq":3,"line":"u1"}`)
	for _, e := range []json.RawMessage{expected, found, expected} {
		if err := d.RecordEcho(ctx, "m1", "box", e); err != nil {
			t.Fatal(err)
		}
	}
	_ = d.RecordEcho(ctx, "m2", "box", json.RawMessage(`{"client_msg_id":"m2"}`))
	_ = d.RecordEcho(ctx, "o1", "box", json.RawMessage(`{"client_msg_id":"o1"}`)) // another machine's send
	_ = d.RecordEcho(ctx, "nope", "box", json.RawMessage(`{"client_msg_id":"nope"}`))
	got, err := d.Echoes(ctx, "box")
	if err != nil || len(got) != 2 {
		t.Fatalf("echoes %s %v", got, err)
	}
	var first struct {
		Line string `json:"line"`
	}
	_ = json.Unmarshal(got[0], &first)
	if first.Line != "u1" {
		t.Fatalf("the found line was replaced: %s", got[0])
	}
	_, _ = d.Exec(ctx, `UPDATE sent_messages SET created_at = persona_shift(persona_now(),-172800) WHERE client_msg_id = 'm2'`)
	if got, _ := d.Echoes(ctx, "box"); len(got) != 1 {
		t.Fatalf("a send older than a day was handed back: %s", got)
	}
}

func TestA2AEchoRestoresWithoutAppSend(t *testing.T) {
	d, ctx := open(t), t.Context()
	id := proto.A2ADeliveryPrefix + "task-1"
	receipt := func(line string) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{"session_id":"child","client_msg_id":%q,"line":%q,"source":{"kind":"conversation","conversation_id":"parent"}}`, id, line))
	}
	for _, entry := range []json.RawMessage{receipt(""), receipt("first"), receipt("")} {
		if err := d.RecordEcho(ctx, id, "box", entry); err != nil {
			t.Fatal(err)
		}
	}
	restored, err := d.Echoes(ctx, "box")
	if err != nil || len(restored) != 1 || !jsonEqual(t, string(restored[0]), string(receipt("first"))) {
		t.Fatalf("restored A2A receipts: %s %v", restored, err)
	}
}

// A connector's secret: stored sealed by the hub, replaced, read back, deleted; another connector has none.
func TestConnectorSecrets(t *testing.T) {
	d, ctx := open(t), context.Background()
	if _, ok, err := d.ConnectorSecret(ctx, "example"); ok || err != nil {
		t.Fatalf("none yet: %v %v", ok, err)
	}
	for _, v := range []string{"sealed-1", "sealed-2"} {
		if err := d.PutConnectorSecret(ctx, "example", v); err != nil {
			t.Fatal(err)
		}
	}
	if v, ok, err := d.ConnectorSecret(ctx, "example"); !ok || err != nil || v != "sealed-2" {
		t.Fatalf("got %q %v %v", v, ok, err)
	}
	if _, ok, _ := d.ConnectorSecret(ctx, "other"); ok {
		t.Fatal("another connector has it")
	}
	if err := d.DeleteConnectorSecret(ctx, "example"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := d.ConnectorSecret(ctx, "example"); ok {
		t.Fatal("still there after delete")
	}
}

// A partially created Codex App conversation keeps requested settings through the manager's typed state.put/load
// boundary until the desktop confirms them; successful setup then clears that intent durably.
func TestNodeSessionsDesktopPendingSettingsRoundTrip(t *testing.T) {
	d, ctx := open(t), context.Background()
	want := NodeSession{Launcher: "codex-app", Cwd: "/work/project", Model: "confirmed-model",
		DesktopPendingModel: "requested-model", DesktopPendingEffort: "high",
		ModelSource: json.RawMessage(`{"kind":"desktop","model":"confirmed-model"}`)}
	if err := d.PutNodeSession(ctx, "server", "desktop-pending", want); err != nil {
		t.Fatal(err)
	}
	load := func() NodeSession {
		t.Helper()
		rows, err := d.NodeSessions(ctx, "server")
		if err != nil {
			t.Fatal(err)
		}
		got, ok := rows["desktop-pending"]
		if !ok {
			t.Fatal("desktop session was not restored")
		}
		var source struct{ Kind, Model string }
		if err := json.Unmarshal(got.ModelSource, &source); err != nil || source.Kind != "desktop" || source.Model != want.Model {
			t.Fatalf("model source was not preserved with pending settings: %s (%v)", got.ModelSource, err)
		}
		return got
	}
	got := load()
	if got.Launcher != want.Launcher || got.Cwd != want.Cwd || got.Model != want.Model ||
		got.DesktopPendingModel != want.DesktopPendingModel || got.DesktopPendingEffort != want.DesktopPendingEffort {
		t.Fatalf("pending settings round trip = %+v", got)
	}
	got.DesktopPendingModel, got.DesktopPendingEffort = "", ""
	if err := d.PutNodeSession(ctx, "server", "desktop-pending", got); err != nil {
		t.Fatal(err)
	}
	if cleared := load(); cleared.DesktopPendingModel != "" || cleared.DesktopPendingEffort != "" || cleared.Model != want.Model {
		t.Fatalf("confirmed setup did not clear pending settings: %+v", cleared)
	}
}

func TestA2ANextCheckUsesTheEarliestUnsettledDelivery(t *testing.T) {
	t.Parallel()
	d := open(t)
	ctx := t.Context()
	if at, err := d.A2ANextCheck(ctx); err != nil || !at.IsZero() {
		t.Fatalf("empty: %v %v", at, err)
	}
	first := time.Unix(1700000000, 0).UTC()
	for i, offset := range []int{60, 10, 30} {
		id := fmt.Sprint(i)
		r, err := d.A2ACreate(ctx, A2ARow{ID: id, Request: id, State: "queued", Body: json.RawMessage("{}")})
		if err != nil {
			t.Fatal(err)
		}
		next := first.Add(time.Duration(offset) * time.Second)
		if ok, err := d.A2AUpdate(ctx, *r, &next); err != nil || !ok {
			t.Fatal(err)
		}
	}
	if at, err := d.A2ANextCheck(ctx); err != nil || !at.Equal(first.Add(10*time.Second)) {
		t.Fatalf("earliest: %v %v", at, err)
	}
}

// migrationsBefore are part's migrations older than the one whose name ends in suffix, and that one's statements.
func migrationsBefore(t *testing.T, part, suffix string) (fstest.MapFS, string) {
	t.Helper()
	names, err := fs.Glob(db.Migrations(), "migrations/"+part+"/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	older := fstest.MapFS{}
	for _, name := range names {
		body, err := fs.ReadFile(db.Migrations(), name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(name, suffix) {
			return older, string(body)
		}
		older[name] = &fstest.MapFile{Data: body}
	}
	t.Fatalf("no %s migration ends in %s", part, suffix)
	return nil, ""
}

func TestResumablePermissionRetainsRefusalAcrossRestart(t *testing.T) {
	d := open(t)
	now := time.Now()
	ix := proto.Interaction{ID: "ask", Kind: proto.IxPermission, MachineID: "host", SessionID: "agent", ToolName: "Read",
		CreatedAt: now, ExpiresAt: now.Add(time.Hour), Resumable: true, AlwaysHonored: new(true), AlwaysScope: proto.AlwaysTool, AlwaysKeys: []string{"tool:Read"}}
	refusal := ix
	refusal.AlwaysHonored, refusal.ToolName = new(false), "Other"
	for _, card := range []proto.Interaction{ix, refusal, ix} {
		if err := d.InsertInteraction(t.Context(), card); err != nil {
			t.Fatal(err)
		}
	}
	kept, _, err := d.ExpireStaleInteractions(t.Context())
	if err != nil || len(kept) != 1 || kept[0].ToolName != ix.ToolName || !kept[0].RefusesAlways() ||
		len(kept[0].AlwaysKeys) != 0 || kept[0].AlwaysScope != "" {
		t.Fatalf("recovered %+v, %v", kept, err)
	}
}
