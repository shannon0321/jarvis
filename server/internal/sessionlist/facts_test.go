package sessionlist

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type factsRow struct {
	Machine   string    `json:"machine_id"`
	Session   string    `json:"session_id"`
	UpdatedAt time.Time `json:"updated_at"`
	Facts     Facts     `json:"f"`
}

type factsQuery struct {
	Query  string         `json:"query"`
	Rows   []string       `json:"rows"`
	Counts map[string]any `json:"counts"`
}

func factsItems() ([]Item, []factsRow) {
	base := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	states := []string{"needs_you", "working", "unread", "idle", "offline", "unknown"}
	var items []Item
	var rows []factsRow
	for n := range 48 {
		machine := []string{"m1", "m2", "mω"}[n%3]
		session := fmt.Sprintf("s%02d", n)
		v := Item{ID: fmt.Sprintf(`["%s","%s"]`, machine, session), Machine: machine, State: states[n%6],
			Project: []string{"/srv/one", "/srv/two", ""}[n/3%3], Group: []string{"g1", "g2", "", "g3"}[n%4],
			Source: []string{"claude", "codex_app_server"}[n%2], Provider: []string{"claude", "codex", "agy"}[n%3],
			PaneSource: []string{"terminal", "feishu", "desktop", "unknown", ""}[n%5],
			// Pairs share a time, so the tuple decides; the fractions are finer than a millisecond.
			UpdatedAt:    base.Add(time.Duration(n/2)*time.Minute + time.Duration(n/2)*time.Microsecond),
			JustFinished: n%6 == 3 && n%4 == 1, BackgroundWaiting: n%6 == 1 && n%4 != 1,
			Private: n%23 == 7, HiddenByDirectory: n%19 == 5, Assistant: n%13 == 4, ChildOnly: n%17 == 6, Supervisor: n%11 == 2}
		var fold Fold
		if n%7 == 3 {
			fold.Root = fmt.Sprintf("s%02d", n-3)
		}
		if n%5 == 1 {
			fold.Todo = []string{"todo_a", "todo_b"}[n%2]
		}
		if n%8 == 3 {
			fold.State = "working"
		}
		if n%8 == 4 {
			fold.State = "needs_you"
		}
		fold.BackgroundWaiting = v.BackgroundWaiting && n%3 == 0
		if fold != (Fold{}) {
			v.Fold = &fold
		}
		v.Summary, v.Full = json.RawMessage(`{}`), json.RawMessage(`{}`)
		items = append(items, v)
		rows = append(rows, factsRow{Machine: machine, Session: session, UpdatedAt: v.UpdatedAt, Facts: v.Facts()})
	}
	return items, rows
}

// The web app selects and counts the pushed rows itself (web/src/lib/rows/session-query.ts). The fixture is this
// index's answer to each query over the same rows.
func TestFactsSelectWhatTheIndexSelects(t *testing.T) {
	items, rows := factsItems()
	index := &Index{}
	byMachine := map[string][]Item{}
	for _, v := range items {
		byMachine[v.Machine] = append(byMachine[v.Machine], v)
	}
	for machine, batch := range byMachine {
		index.Replace(machine, batch)
	}
	pair := func(key, machine, value string) string {
		raw, _ := json.Marshal([]string{machine, value})
		return key + "=" + url.QueryEscape(string(raw))
	}
	var queries []factsQuery
	for _, q := range []string{"", "roots=1", "agents_only=1", "agents_only=1&roots=1", "include_hidden=1",
		"state=needs_you", "state=needs_you&roots=1", "state=working&roots=1", "agents_only=1&roots=1&state=needs_you",
		"agents_only=1&roots=1&state=idle&just_finished=1", "state=idle&just_finished=0", "roots=1&just_finished=1",
		"state=working&waiting=1", "state=working&waiting=0&roots=1", "waiting=1&roots=1", "machine_id=m1", "machine_id=m2&roots=1&agents_only=1",
		"project=%2Fsrv%2Fone&roots=1", "group=g2", "source=claude", "provider=agy&roots=1", "pane_source=feishu", "exclude_pane_source=feishu&roots=1&agents_only=1",
		"todo=todo_a", "todo=none&roots=1&agents_only=1", "supervisor=1&agents_only=1&roots=1", "supervisor=0", "agents_only=1&todo=todo_b",
		"parent_session_id=s00&machine_id=m1", "parent_session_id=s07&machine_id=m2&agents_only=1",
		"roots=1&" + pair("place", "m1", "/srv/one") + "&" + pair("place", "m2", ""),
		pair("space", "mω", "g1") + "&" + pair("space", "m2", "g2")} {
		values, err := url.ParseQuery(q)
		if err != nil {
			t.Fatal(err)
		}
		options, err := Parse(values)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		options.Limit = maxLimit
		page, err := index.Query(options)
		if err != nil {
			t.Fatal(err)
		}
		counts, err := index.Counts(options)
		if err != nil {
			t.Fatal(err)
		}
		if page.HasMore || page.Total != counts.Total {
			t.Fatalf("%s: a fixture query must fit one page", q)
		}
		raw, _ := json.Marshal(counts)
		said := map[string]any{}
		if err := json.Unmarshal(raw, &said); err != nil {
			t.Fatal(err)
		}
		delete(said, "revision")
		queries = append(queries, factsQuery{Query: q, Rows: selectedIDs(index, options), Counts: said})
	}
	data, err := json.MarshalIndent(map[string]any{"rows": rows, "queries": queries}, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	path := filepath.Join("..", "..", "..", "spec", "fixtures", "session-rows", "queries.json")
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	golden, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(golden, data) {
		t.Fatalf("%s differs (%v); after an intended change: UPDATE_GOLDEN=1 go test ./internal/sessionlist -run '^TestFactsSelectWhatTheIndexSelects$'", path, err)
	}
}

func selectedIDs(i *Index, o Options) []string {
	i.mu.Lock()
	defer i.mu.Unlock()
	o, err := validate(o)
	if err != nil {
		panic(err)
	}
	ids := []string{}
	for _, e := range i.fullResult(o.filters()).events {
		ids = append(ids, e.id)
	}
	return ids
}
