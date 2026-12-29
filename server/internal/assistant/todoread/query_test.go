package todoread

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

var (
	shanghai = time.FixedZone("CST", 8*3600)
	listNow  = time.Date(2026, 12, 14, 10, 0, 0, 0, shanghai)
)

func decode(t *testing.T, args string) List {
	t.Helper()
	a, err := DecodeList(json.RawMessage(args), listNow, shanghai)
	if err != nil {
		t.Fatalf("%s: %v", args, err)
	}
	return a
}

// Every argument todo_list had before keeps its meaning and defaults; the new ones are off when left out.
func TestDecodeListKeepsTheOldArgumentsAndDefaults(t *testing.T) {
	a := decode(t, `{}`)
	if a.Status != "open" || a.Limit != 50 || a.Sort != SortDefault || a.Offset != 0 || !a.From.IsZero() || !a.To.IsZero() ||
		a.Exclude != nil || a.HasRepos != nil || a.NeedsOwner != nil {
		t.Fatalf("defaults: %+v", a)
	}
	if a := decode(t, `{"limit":999,"status":"DONE","kind":"Concern","query":"  Alpha "}`); a.Limit != MaxLimit || a.Status != "done" ||
		a.Kind != managerstore.KindConcern || a.Query != "alpha" {
		t.Fatalf("old arguments: %+v", a)
	}
}

// since and until read RFC 3339, a whole day, a local clock time and how long ago; a bad one names what it accepts.
func TestDecodeListReadsTheTimeWindow(t *testing.T) {
	day := func(d int) time.Time { return time.Date(2026, 12, d, 0, 0, 0, 0, shanghai) }
	for _, tc := range []struct {
		args     string
		from, to time.Time
	}{
		{`{"since":"7d"}`, listNow.Add(-7 * 24 * time.Hour), time.Time{}},
		{`{"since":"2w","until":"24h"}`, listNow.Add(-14 * 24 * time.Hour), listNow.Add(-24 * time.Hour)},
		{`{"since":"90m"}`, listNow.Add(-90 * time.Minute), time.Time{}},
		{`{"since":"2026-12-07","until":"2026-12-13"}`, day(7), day(14)}, // a day is whole: until its end
		{`{"since":"2026-12-07T09:30:00+08:00"}`, time.Date(2026, 12, 7, 9, 30, 0, 0, shanghai), time.Time{}},
		{`{"until":"2026-12-07 18:00"}`, time.Time{}, time.Date(2026, 12, 7, 18, 0, 0, 0, shanghai)},
		{`{"since":"2026-12-06T23:00:00Z"}`, time.Date(2026, 12, 7, 7, 0, 0, 0, shanghai), time.Time{}},
	} {
		a := decode(t, tc.args)
		if !a.From.Equal(tc.from) || !a.To.Equal(tc.to) {
			t.Fatalf("%s: window %v – %v, want %v – %v", tc.args, a.From, a.To, tc.from, tc.to)
		}
	}
	for _, tc := range []struct{ args, want string }{
		{`{"since":"last week"}`, `since "last week": use RFC 3339`},
		{`{"until":"-3d"}`, `until "-3d"`},
		{`{"since":"-2h"}`, `since "-2h"`},
		{`{"since":"2026-12-13","until":"2026-12-07"}`, "must be before until"},
		{`{"since":"1d","until":"1d"}`, "must be before until"},
		{`{"sort":"priority"}`, "sort must be default, updated, created or done"},
		{`{"cursor":"50"}`, `cursor "50" is not one a todo_list page gave`},
		{`{"cursor":"o-1"}`, "is not one a todo_list page gave"},
		{`{"exclude_project":7}`, "exclude_project must be a project label or a list of them"},
		{`{"status":"later"}`, `status must be open, done or all, not "later"`},
	} {
		if _, err := DecodeList(json.RawMessage(tc.args), listNow, shanghai); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: err %v, want %q", tc.args, err, tc.want)
		}
	}
}

func TestDecodeListReadsOneOrManyExcludedProjects(t *testing.T) {
	if a := decode(t, `{"exclude_project":" billing "}`); fmt.Sprint(a.Exclude) != "[billing]" {
		t.Fatalf("one: %q", a.Exclude)
	}
	if a := decode(t, `{"exclude_project":["billing","", "shadow","billing"]}`); fmt.Sprint(a.Exclude) != "[billing shadow]" {
		t.Fatalf("many: %q", a.Exclude)
	}
	if a := decode(t, `{"exclude_project":null}`); a.Exclude != nil {
		t.Fatalf("null: %q", a.Exclude)
	}
	a := decode(t, `{"exclude_project":["billing"]}`)
	if a.MatchesMetadata("billing", "", false, false, false) || !a.MatchesMetadata("atlas", "", false, false, false) ||
		!a.MatchesMetadata("", "", false, false, false) {
		t.Fatal("an excluded project's to-do was kept, or another one left out")
	}
}

type row struct {
	id string
	f  Facts
}

func ids(page []row) string {
	var out []string
	for _, r := range page {
		out = append(out, r.id)
	}
	return strings.Join(out, " ")
}

func rowsAt() []row {
	at := func(d, h int) time.Time { return time.Date(2026, 12, d, h, 0, 0, 0, time.UTC) }
	done := at(12, 9)
	pin := at(13, 0)
	return []row{
		{"old_open", Facts{Created: at(1, 0), Updated: at(9, 0)}},
		{"pinned", Facts{Created: at(2, 0), Updated: at(3, 0), Pinned: &pin}},
		{"pr_open", Facts{Created: at(8, 0), Updated: at(11, 0), PR: PR{URL: "https://github.com/acme/app/pull/7"}, Needs: []string{NeedCard}}},
		{"repo_done", Facts{Created: at(5, 0), Updated: at(12, 9), Done: &done, Repos: 2}},
		{"personal", Facts{Created: at(10, 0), Updated: at(10, 0), Needs: []string{NeedPersonal}}},
	}
}

func selectRows(t *testing.T, args string) ([]row, int) {
	t.Helper()
	return Select(decode(t, args), rowsAt(), func(r row) Facts { return r.f })
}

func TestSelectKeepsTheDefaultOrder(t *testing.T) {
	page, total := selectRows(t, `{"status":"all"}`)
	if total != 5 || ids(page) != "pinned personal pr_open old_open repo_done" {
		t.Fatalf("default order %q of %d", ids(page), total)
	}
}

func TestSelectFiltersTheWindowRepositoriesAndOwnerNeeds(t *testing.T) {
	for _, tc := range []struct{ args, want string }{
		// The window bounds updated unless sort names another time; since includes its own moment, until excludes it.
		{`{"since":"2026-12-09T00:00:00Z","until":"2026-12-11T00:00:00Z"}`, "personal old_open"},
		{`{"since":"2026-12-09","until":"2026-12-11"}`, "personal pr_open old_open"}, // whole days in the owner's zone
		{`{"sort":"created","since":"2026-12-05"}`, "personal pr_open repo_done"},
		{`{"sort":"done","since":"2026-12-01"}`, "repo_done"},
		{`{"has_repos":true}`, "pr_open repo_done"},
		{`{"has_repos":false}`, "pinned personal old_open"},
		{`{"needs_owner":true}`, "personal pr_open"},
		{`{"needs_owner":false,"has_repos":false}`, "pinned old_open"},
	} {
		if page, _ := selectRows(t, tc.args); ids(page) != tc.want {
			t.Fatalf("%s: %q, want %q", tc.args, ids(page), tc.want)
		}
	}
}

func TestSelectSortsByTheNamedTime(t *testing.T) {
	for _, tc := range []struct{ args, want string }{
		{`{"sort":"updated"}`, "repo_done pr_open personal old_open pinned"},
		{`{"sort":"created"}`, "personal pr_open repo_done pinned old_open"},
		{`{"sort":"done"}`, "repo_done pr_open personal old_open pinned"}, // not done: after, newest change first
	} {
		if page, _ := selectRows(t, tc.args); ids(page) != tc.want {
			t.Fatalf("%s: %q, want %q", tc.args, ids(page), tc.want)
		}
	}
}

// Pages follow on from the cursor the previous footer gave, and the total stays the number that matched.
func TestSelectAndRenderPageThroughTheCursor(t *testing.T) {
	line := func(r row) string { return r.id }
	a := decode(t, `{"sort":"updated","limit":2}`)
	page, total := Select(a, rowsAt(), func(r row) Facts { return r.f })
	got, _ := RenderPage(a, page, total, time.UTC, line, func(row) string { return "" })
	want := "5 to-do(s), times in UTC:\n- repo_done\n- pr_open\n… and 3 more: filter, raise limit (at most 200), or pass cursor=\"o2\" for the next page.\n"
	if got != want {
		t.Fatalf("first page:\n%s\nwant:\n%s", got, want)
	}
	a = decode(t, `{"sort":"updated","limit":2,"cursor":"o4"}`)
	page, total = Select(a, rowsAt(), func(r row) Facts { return r.f })
	if got, _ := RenderPage(a, page, total, time.UTC, line, func(row) string { return "" }); got != "5 to-do(s), 5–5 shown, times in UTC:\n- pinned\n" {
		t.Fatalf("last page: %q", got)
	}
	a = decode(t, `{"cursor":"o9"}`)
	page, total = Select(a, rowsAt(), func(r row) Facts { return r.f })
	if got, _ := RenderPage(a, page, total, time.UTC, line, func(row) string { return "" }); !strings.Contains(got, "No to-dos from position 9: 5 match") {
		t.Fatalf("past the end: %q", got)
	}
	if got, _ := RenderPage(a, []row(nil), 0, time.UTC, line, func(row) string { return "" }); got != "No to-dos match." {
		t.Fatalf("none: %q", got)
	}
}

// A long page ends where a runtime would cut its middle out, and its cursor goes on from there: every to-do is on one
// page, once, whatever the limit.
func TestALongListPagesBySizeAndLosesNothing(t *testing.T) {
	t.Parallel()
	const n = 137
	var all []int
	for i := range n {
		all = append(all, i)
	}
	line := func(i int) string { return fmt.Sprintf("todo_%03d %s", i, strings.Repeat("标题与状态", 12+i%20)) }
	seen, pages := map[string]int{}, 0
	for a := (List{Limit: MaxLimit}); ; pages++ {
		out, err := RenderPage(a, all[a.Offset:], n, time.UTC, line, func(int) string { return "" })
		if err != nil || len(out) > 10_000 || pages > n {
			t.Fatalf("page %d of %d bytes: %v", pages, len(out), err)
		}
		for _, id := range regexp.MustCompile(`todo_\d+`).FindAllString(out, -1) {
			seen[id]++
		}
		_, rest, more := strings.Cut(out, "pass cursor=\"")
		if !more {
			break
		}
		if strings.Contains(out, "raise limit") {
			t.Fatalf("a page that its size ended says a higher limit would help:\n%s", out[len(out)-200:])
		}
		cursor, _, _ := strings.Cut(rest, "\"")
		if a.Offset, err = readCursor(cursor); err != nil {
			t.Fatal(err)
		}
	}
	if len(seen) != n || pages == 0 {
		t.Fatalf("%d of %d to-dos over %d pages", len(seen), n, pages+1)
	}
	for id, times := range seen {
		if times != 1 {
			t.Errorf("%s is listed %d times", id, times)
		}
	}
	if out, _ := RenderPage(List{Limit: 5}, []int{7}, 1, time.UTC, func(int) string { return strings.Repeat("long ", 4000) }, func(int) string { return "" }); len(out) < 20_000 {
		t.Fatal("a single to-do longer than a page was left out")
	}
}

func TestNeedsOwnerNamesEveryReasonInOrderAndNoneWhenDone(t *testing.T) {
	all := NeedsFacts{Decisions: 2, Cards: 1, Ask: true, Question: true, Held: true, Personal: true}
	if got := strings.Join(NeedsOwner(all), ","); got != "decision,card,ask,question,held,personal" {
		t.Fatalf("reasons %s", got)
	}
	all.Done = true
	if got := NeedsOwner(all); got != nil {
		t.Fatalf("a done to-do needs %v", got)
	}
	if got := NeedsOwner(NeedsFacts{}); got != nil {
		t.Fatalf("nothing needs %v", got)
	}
}

func TestListLineAddsDatesStagePRDeliveryReposAndNeeds(t *testing.T) {
	done := time.Date(2026, 12, 13, 2, 20, 0, 0, time.UTC)
	f := Facts{Created: time.Date(2026, 12, 8, 1, 0, 0, 0, time.UTC), Updated: time.Date(2026, 12, 12, 6, 3, 0, 0, time.UTC), Done: &done,
		Stage: "review", PR: PR{URL: "https://github.com/acme/app/pull/123", State: "open", Draft: true, Review: "changes_requested", Checks: "failing", Conflicts: true},
		MorePRs: 1, Delivery: "merged", Gate: "waiting for the release window", Repos: 2, Needs: []string{NeedCard, NeedHeld}}
	got := ListLine(LineData{ID: "todo_1", Title: "Ship it", Done: true}, f, shanghai, "2006-01-02 Mon 15:04")
	want := `todo_1 "Ship it" [done] · created 2026-12-08 · updated 2026-12-12 14:03 · done 2026-12-13 10:20 · stage review` +
		` · PR app#123, open draft, review changes_requested, checks failing, conflicts (+1 earlier PR) · delivery merged` +
		` (held: waiting for the release window) · repos 2 · needs owner: card, held`
	if got != want {
		t.Fatalf("line:\n%s\nwant:\n%s", got, want)
	}
	if got := ListLine(LineData{ID: "todo_2", Title: "Plain"}, Facts{}, time.UTC, ""); got != `todo_2 "Plain" [open]` {
		t.Fatalf("no facts: %q", got)
	}
}

func TestPRRefShortensKnownLinks(t *testing.T) {
	for in, want := range map[string]string{
		"https://github.com/acme/app/pull/7":                      "app#7",
		"https://gitlab.example.com/group/app/-/merge_requests/9": "app!9",
		"https://code.example.com/acme/app/pulls/12/files":        "app#12",
		"not a link": "not a link",
	} {
		if got := prRef(in); got != want {
			t.Fatalf("%s: %s, want %s", in, got, want)
		}
	}
}

// The reminder reader moved here unchanged: the same days, clock times, refusals and messages.
func TestSetRemindReadsAndRefusesAsBefore(t *testing.T) {
	parse := func(v string, now time.Time, loc *time.Location) (time.Time, error) {
		if d, err := time.ParseDuration(v); err == nil {
			return now.Add(d), nil
		}
		if t, err := time.Parse(time.RFC3339, v); err == nil {
			return t, nil
		}
		return time.Time{}, errors.New("can't read time")
	}
	var e managerstore.TodoEdit
	if err := SetRemind(&e, "2h", listNow, shanghai, "2006-01-02 15:04", parse); err != nil || !e.SetRemind || !e.RemindAt.Equal(listNow.Add(2*time.Hour)) {
		t.Fatalf("2h: %v %+v", err, e)
	}
	if err := SetRemind(&e, "2026-12-15T09:00", listNow, shanghai, "2006-01-02 15:04", parse); err != nil ||
		!e.RemindAt.Equal(time.Date(2026, 12, 15, 9, 0, 0, 0, shanghai)) || e.RemindAt.Location() != time.UTC {
		t.Fatalf("clock time: %v %+v", err, e)
	}
	for v, want := range map[string]string{
		"2026-12-15": `remind "2026-12-15" is a day: give the time too`,
		"-2h":        "remind 2026-12-14 08:00 is in the past (now is 2026-12-14 10:00)",
		"soon":       "remind: can't read time",
	} {
		if err := SetRemind(&e, v, listNow, shanghai, "2006-01-02 15:04", parse); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: %v, want %q", v, err, want)
		}
	}
	if err := SetRemind(&e, " ", listNow, shanghai, "", parse); err != nil || e.RemindAt != nil {
		t.Fatalf("clear: %v %+v", err, e)
	}
}

func TestOptionalTextTellsLeftOutFromNull(t *testing.T) {
	if v, set, err := OptionalText(nil, "notes"); v != "" || set || err != nil {
		t.Fatal("left out")
	}
	if v, set, err := OptionalText(json.RawMessage("null"), "notes"); v != "" || !set || err != nil {
		t.Fatal("null")
	}
	if v, set, err := OptionalText(json.RawMessage(`"x"`), "notes"); v != "x" || !set || err != nil {
		t.Fatal("text")
	}
	if _, _, err := OptionalText(json.RawMessage(`3`), "notes"); err == nil || err.Error() != "notes must be a string (or null to clear it)" {
		t.Fatalf("number: %v", err)
	}
}

// needs_owner follows whose move the view says it is: someone else's move needs nothing of the owner, whatever is
// listed, and an owner's move no listed reason names says its view's reason.
func TestNeedsOwnerFollowsTheNextActor(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		f    NeedsFacts
		want string
	}{
		{"an interruption its supervisor holds", NeedsFacts{Actor: "supervisor", Why: "interrupted", Question: true}, ""},
		{"an escalated question is Main's", NeedsFacts{Actor: "main", Question: true}, ""},
		{"an interruption only the owner can recover", NeedsFacts{Actor: "owner", Why: "interrupted"}, "interrupted"},
		{"a decision the owner holds", NeedsFacts{Actor: "owner", Why: "owner_decides", Ask: true}, "ask"},
		{"no view worked out", NeedsFacts{Question: true}, "question"},
	} {
		if got := strings.Join(NeedsOwner(c.f), ","); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
