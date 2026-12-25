package inboxview

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func list(t *testing.T, mux *http.ServeMux, query string) Page {
	t.Helper()
	var p Page
	rec := do(mux, "GET", "/api/v1/inbox/items?"+query, "", "")
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &p) != nil {
		t.Fatalf("list %s: %d %s", query, rec.Code, rec.Body)
	}
	return p
}

func ids(p Page) string {
	var out []string
	for _, it := range p.Items {
		out = append(out, it.ID+"="+it.State)
	}
	return strings.Join(out, ",")
}

func TestItemsAreOpenHandledOrArchivedWithCountsForEveryTab(t *testing.T) {
	t.Parallel()
	_, _, mux := newView(t)
	if p := list(t, mux, "state=open"); ids(p) != "http:c=open,http:b=open,http:a=open" ||
		p.Counts["open"] != 3 || p.Counts["handled"] != 0 || p.Counts["archived"] != 0 || p.Counts["all"] != 3 {
		t.Fatalf("open: %s %v", ids(p), p.Counts)
	}
	rec := do(mux, "POST", "/api/v1/inbox/items/http:a/mark", "", `{"state":"handled","triage_note":"  Replied:  on it ",
		"linked_a2a_task_id":"xa2a_1","linked_todo_id":"todo_7"}`)
	var d Detail
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &d) != nil || d.State != StateHandled ||
		d.TriageNote != "Replied: on it" || d.HandledBy != "owner" || d.HandledAt == nil || d.LinkedA2ATaskID != "xa2a_1" ||
		d.LinkedTodoID != "todo_7" || d.DoneAt == nil {
		t.Fatalf("mark handled: %d %s", rec.Code, rec.Body)
	}
	if rec := do(mux, "POST", "/api/v1/inbox/items/http:b/state", "", `{"done":true}`); rec.Code != http.StatusOK {
		t.Fatalf("legacy file: %d", rec.Code)
	}
	p := list(t, mux, "state=handled")
	if ids(p) != "http:a=handled" || p.Counts["open"] != 1 || p.Counts["handled"] != 1 || p.Counts["archived"] != 1 {
		t.Fatalf("handled: %s %v", ids(p), p.Counts)
	}
	if p := list(t, mux, "state=archived"); ids(p) != "http:b=archived" {
		t.Fatalf("archived: %s", ids(p))
	}
	if p := list(t, mux, "state=done"); ids(p) != "http:b=archived,http:a=handled" {
		t.Fatalf("legacy done: %s", ids(p))
	}
	// Filing a handled item keeps it handled; reopening clears who handled it but keeps the note and links.
	if rec := do(mux, "POST", "/api/v1/inbox/items/http:a/state", "", `{"done":true}`); !strings.Contains(rec.Body.String(), `"state":"handled"`) {
		t.Fatalf("filing a handled item: %s", rec.Body)
	}
	rec = do(mux, "POST", "/api/v1/inbox/items/http:a/mark", "", `{"state":"open"}`)
	d = Detail{}
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &d) != nil || d.State != StateOpen || d.DoneAt != nil ||
		d.HandledBy != "" || d.TriageNote != "Replied: on it" || d.LinkedA2ATaskID != "xa2a_1" {
		t.Fatalf("reopen: %s", rec.Body)
	}
	for _, body := range []string{`{"state":"done"}`, `{"state":"handled","triage_note":"` + strings.Repeat("x", 501) + `"}`,
		`{"state":"handled","linked_todo_id":"has space"}`, `{"state":"handled","extra":1}`} {
		if rec := do(mux, "POST", "/api/v1/inbox/items/http:a/mark", "", body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}
	if rec := do(mux, "POST", "/api/v1/inbox/items/http:a/mark", "scoped", `{"state":"handled"}`); rec.Code != http.StatusForbidden {
		t.Errorf("a scoped device marked an item: %d", rec.Code)
	}
}

func TestAddressedToComesFromTheChannelAndFiltersTheList(t *testing.T) {
	t.Parallel()
	_, book, mux := newView(t)
	book.mu.Lock()
	ch := book.items["http:a"]["meta"].(map[string]any)["channel"].(map[string]any)
	ch["addressed_to"] = "both"
	book.items["http:c"]["meta"].(map[string]any)["channel"].(map[string]any)["addressed_to"] = "assistant"
	book.items["http:b"]["meta"] = map[string]any{"channel": map[string]any{"adapter_id": "x", "addressed_to": "someone-new"}}
	book.mu.Unlock()
	if p := list(t, mux, "addressed_to=owner"); ids(p) != "http:a=open" || p.Counts["all"] != 1 {
		t.Fatalf("to the owner: %s %v", ids(p), p.Counts)
	}
	if p := list(t, mux, "addressed_to=assistant"); ids(p) != "http:c=open,http:a=open" {
		t.Fatalf("to the assistant: %s", ids(p))
	}
	var d Detail
	_ = json.Unmarshal(do(mux, "GET", "/api/v1/inbox/items/http:a", "", "").Body.Bytes(), &d)
	if d.AddressedTo != "both" {
		t.Fatalf("detail: %+v", d.Item)
	}
	d = Detail{}
	_ = json.Unmarshal(do(mux, "GET", "/api/v1/inbox/items/http:b", "", "").Body.Bytes(), &d)
	if d.AddressedTo != "" {
		t.Fatalf("an unknown addressee was kept: %q", d.AddressedTo)
	}
}

func TestACompletedDelegationHandlesItsItemAndOthersOnlyLinkIt(t *testing.T) {
	t.Parallel()
	d, _, _ := newView(t)
	ctx := context.Background()
	if err := d.LinkA2A(ctx, "http:a", "xa2a_1", "accepted", "", ""); err != nil {
		t.Fatal(err)
	}
	v, _ := d.Get(ctx, "http:a")
	if v.State != StateOpen || v.LinkedA2ATaskID != "xa2a_1" {
		t.Fatalf("accepted: %+v", v.Item)
	}
	if err := d.LinkA2A(ctx, "http:a", "xa2a_1", "completed", "Sent the reminder\n to the group.", "peer:helper"); err != nil {
		t.Fatal(err)
	}
	v, _ = d.Get(ctx, "http:a")
	if v.State != StateHandled || v.HandledBy != "peer:helper" || v.TriageNote != "Sent the reminder to the group." || v.DoneAt == nil {
		t.Fatalf("completed: %+v", v.Item)
	}
	if err := d.LinkA2A(ctx, "http:zz", "xa2a_2", "completed", "x", "peer:helper"); err == nil {
		t.Fatal("an unknown item was linked")
	}
}

func TestTheInboxToolsListOpenAndMarkForTheMainConversation(t *testing.T) {
	t.Parallel()
	d, _, _ := newView(t)
	ctx := context.Background()
	res, _ := d.Tool(ctx, "inbox_list", json.RawMessage(`{"limit":2}`))
	text := res.Content[0].Text
	if res.IsError || !strings.Contains(text, `"item_id":"http:c"`) || !strings.Contains(text, `"more":true`) ||
		!strings.Contains(text, `"open":3`) {
		t.Fatalf("inbox_list: %s", text)
	}
	res, _ = d.Tool(ctx, "inbox_get", json.RawMessage(`{"item_id":"http:a"}`))
	if res.IsError || !strings.Contains(res.Content[0].Text, "the whole text of http:a") {
		t.Fatalf("inbox_get: %s", res.Content[0].Text)
	}
	res, _ = d.Tool(ctx, "inbox_mark", json.RawMessage(`{"item_id":"http:a","state":"handled","triage_note":"Delegated","linked_a2a_task_id":"xa2a_9"}`))
	if res.IsError || !strings.Contains(res.Content[0].Text, `"state":"handled"`) || !strings.Contains(res.Content[0].Text, `"linked_a2a_task_id":"xa2a_9"`) {
		t.Fatalf("inbox_mark: %s", res.Content[0].Text)
	}
	v, _ := d.Get(ctx, "http:a")
	if v.HandledBy != "assistant" {
		t.Fatalf("handled by %q", v.HandledBy)
	}
	for _, c := range []struct{ name, args string }{{"inbox_list", `{"state":"done"}`}, {"inbox_get", `{"item_id":"nope"}`},
		{"inbox_mark", `{"item_id":"http:a","state":"later"}`}, {"inbox_list", `{"bogus":1}`}, {"inbox_drop", `{}`}} {
		if res, _ := d.Tool(ctx, c.name, json.RawMessage(c.args)); !res.IsError {
			t.Errorf("%s %s was accepted: %s", c.name, c.args, res.Content[0].Text)
		}
	}
}

// item_ids marks several items in one call and answers with a count and the failures only; item_id alone keeps its
// answer, the item.
func TestInboxMarkMarksABatchAndAnswersCompactly(t *testing.T) {
	t.Parallel()
	d, book, _ := newView(t)
	ctx := context.Background()
	at := time.Date(2026, 12, 10, 4, 0, 0, 0, time.UTC)
	ids := []string{"http:a", "http:b", "http:c"}
	for i := range 7 {
		id := fmt.Sprintf("http:x%d", i)
		book.items[id] = item(id, "ci-alerts", at.Add(time.Duration(i)*time.Second), nil)
		ids = append(ids, id)
	}
	batch := append(ids, "http:missing", "http:a") // 12: ten items, an unknown id and a repeat
	args, _ := json.Marshal(map[string]any{"item_ids": batch, "state": "archived", "triage_note": "Filed in bulk"})
	res, _ := d.Tool(ctx, "inbox_mark", args)
	text := res.Content[0].Text
	if res.IsError || text != `{"updated_count":10,"failed":[{"item_id":"http:missing","reason":"no such item"}]}` {
		t.Fatalf("batch: %s", text)
	}
	for _, id := range ids {
		if v, _ := d.Get(ctx, id); v.State != StateArchived || v.TriageNote != "Filed in bulk" || v.DoneAt == nil {
			t.Errorf("%s: %+v", id, v.Item)
		}
	}
	// Both given are merged; a clean batch names no failures.
	res, _ = d.Tool(ctx, "inbox_mark", json.RawMessage(`{"item_id":"http:a","item_ids":["http:b","http:a"],"state":"open"}`))
	if text := res.Content[0].Text; res.IsError || text != `{"updated_count":2}` {
		t.Fatalf("merged: %s", text)
	}
	// item_id alone answers with the item, as before.
	res, _ = d.Tool(ctx, "inbox_mark", json.RawMessage(`{"item_id":"http:c","state":"handled"}`))
	if text := res.Content[0].Text; res.IsError || !strings.Contains(text, `"item_id":"http:c"`) || !strings.Contains(text, `"state":"handled"`) ||
		strings.Contains(text, "updated_count") {
		t.Fatalf("single: %s", text)
	}
	many := make([]string, 51)
	for i := range many {
		many[i] = fmt.Sprintf("http:n%d", i)
	}
	tooMany, _ := json.Marshal(map[string]any{"item_ids": many, "state": "handled"})
	for _, refused := range []string{string(tooMany), `{"state":"handled"}`, `{"item_ids":[],"state":"handled"}`, `{"item_ids":[""],"state":"handled"}`,
		`{"item_ids":["http:a"],"state":"later"}`} {
		if res, _ := d.Tool(ctx, "inbox_mark", json.RawMessage(refused)); !res.IsError {
			t.Errorf("accepted %.80s: %s", refused, res.Content[0].Text)
		}
	}
	if v, _ := d.Get(ctx, "http:a"); v.State != StateOpen {
		t.Errorf("a refused call changed an item: %+v", v.Item)
	}
}
