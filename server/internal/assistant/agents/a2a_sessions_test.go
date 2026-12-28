package agents

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// listPeers are external Agents as a2a_sessions lists them.
type listPeers struct {
	Peers
	list []any
}

func (p listPeers) PeerSessions(context.Context) ([]any, error) { return p.list, nil }

// listedAgent is what one entry of a2a_sessions says about an Agent.
type listedAgent struct {
	Kind    string `json:"kind"`
	Session string `json:"session_id"`
	Status  string `json:"status"`
}

// listedPage is one page of a long a2a_sessions list.
type listedPage struct {
	Text  string `json:"text"`
	Total int    `json:"total_bytes"`
	Next  string `json:"next_cursor"`
}

// a2aSwarm puts 120 sessions on box, their statuses mixed in the order the computer reports them: 10 working, 10
// blocked, 40 idle, 20 done and 40 ended (offline, to resume). It returns the ids of the working and blocked ones.
func a2aSwarm(h *a2aTestHub, now time.Time) (atWork []string) {
	statuses := []string{proto.StatusOffline, proto.StatusIdle, proto.StatusDone, proto.StatusOffline, proto.StatusIdle, proto.StatusWorking}
	var rows []proto.Session
	for i := range 120 {
		status := statuses[i%len(statuses)]
		if i%12 == 11 {
			status = proto.StatusBlocked
		}
		id := fmt.Sprintf("s-%03d", i)
		if status == proto.StatusWorking || status == proto.StatusBlocked {
			atWork = append(atWork, id)
		}
		rows = append(rows, proto.Session{SessionID: id, Title: fmt.Sprintf("Look into the retry of upload %03d on the build farm", i),
			Agent: "claude", Launcher: "claude", Status: status, SourceKind: "runtime", Attached: true, UpdatedAt: now,
			Capabilities: &proto.SessionCapabilities{Send: true, Read: true, StopCause: proto.StopIdle}})
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sessions["box"] = rows
	return atWork
}

// listedPageOf is the answer of a2a_sessions with args as a page.
func listedPageOf(t *testing.T, s *Domain, from Ref, args map[string]any) listedPage {
	t.Helper()
	text, failed := a2aTool(t, s, from, "a2a_sessions", args)
	var p listedPage
	if failed || json.Unmarshal([]byte(text), &p) != nil || p.Text == "" {
		t.Fatalf("a2a_sessions %v: %s", args, text)
	}
	return p
}

// listedPages reads the list args ask for to its end, following next_cursor.
func listedPages(t *testing.T, s *Domain, from Ref, args map[string]any) []listedPage {
	t.Helper()
	var pages []listedPage
	for range 20 {
		p := listedPageOf(t, s, from, args)
		pages = append(pages, p)
		if p.Next == "" {
			return pages
		}
		next := map[string]any{"cursor": p.Next}
		for k, v := range args {
			if k != "cursor" {
				next[k] = v
			}
		}
		args = next
	}
	t.Fatalf("a2a_sessions %v: no last page", args)
	return nil
}

// listedAgents reads the entries of text, one a line: a line cut in two would not parse.
func listedAgents(t *testing.T, text string) []listedAgent {
	t.Helper()
	var out []listedAgent
	for line := range strings.SplitSeq(strings.TrimSuffix(text, "\n"), "\n") {
		var e listedAgent
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("not a whole entry: %q: %v", line, err)
		}
		out = append(out, e)
	}
	return out
}

func listedText(pages []listedPage) string {
	var b strings.Builder
	for _, p := range pages {
		b.WriteString(p.Text)
	}
	return b.String()
}

func TestA2ASessionsAnswersALongListInPagesWorkingFirst(t *testing.T) {
	t.Parallel()
	s, h, _, _, from, _ := a2aFixture(t)
	atWork := a2aSwarm(h, h.clock.now)
	s.peers = listPeers{list: []any{map[string]string{"kind": "external", "session_id": "peer:reviewer", "status": "available"}}}

	pages := listedPages(t, s, from.Ref, map[string]any{})
	if len(pages) < 2 {
		t.Fatalf("one page of %d bytes", pages[0].Total)
	}
	for i, p := range pages {
		if len(p.Text) > 8<<10 || p.Next != "" && !strings.HasSuffix(p.Text, "\n") {
			t.Errorf("page %d: %d bytes, ending %q", i+1, len(p.Text), p.Text[len(p.Text)-20:])
		}
		listedAgents(t, p.Text) // every page holds whole entries
	}
	first := listedAgents(t, pages[0].Text)
	for i, id := range atWork {
		if first[i].Session != id || first[i].Status != proto.StatusWorking && first[i].Status != proto.StatusBlocked {
			t.Errorf("page 1, entry %d: %+v, want the Agent at work %s", i, first[i], id)
		}
	}

	whole := listedText(pages)
	if len(whole) != pages[0].Total {
		t.Fatalf("pages hold %d of %d bytes", len(whole), pages[0].Total)
	}
	var free []string
	for i := range 120 {
		if id := fmt.Sprintf("s-%03d", i); !slices.Contains(atWork, id) && i%6 != 0 && i%6 != 3 { // those two are offline
			free = append(free, id)
		}
	}
	// At work, then free (idle and done, then the external ones); each by id, each session once.
	want := slices.Concat(atWork, free, []string{"peer:reviewer"})
	var got []string
	for _, e := range listedAgents(t, whole) {
		got = append(got, e.Session)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("listed %d: %v\nwant %d: %v", len(got), got, len(want), want)
	}
}

func TestA2ASessionsCursorHoldsWhileTheListStaysTheSame(t *testing.T) {
	t.Parallel()
	s, h, _, _, from, _ := a2aFixture(t)
	a2aSwarm(h, h.clock.now)
	first := listedPageOf(t, s, from.Ref, map[string]any{})
	second := listedPageOf(t, s, from.Ref, map[string]any{"cursor": first.Next})

	// The computer reports the same sessions in another order: the same list, so the cursor goes on.
	h.mu.Lock()
	slices.Reverse(h.sessions["box"])
	h.mu.Unlock()
	if again := listedPageOf(t, s, from.Ref, map[string]any{"cursor": first.Next}); again.Text != second.Text {
		t.Fatalf("page 2 changed: %q", again.Text)
	}
	// A smaller max_bytes cuts smaller pages of the same list.
	if small := listedPageOf(t, s, from.Ref, map[string]any{"cursor": first.Next, "max_bytes": 512}); len(small.Text) > 512 ||
		!strings.HasPrefix(second.Text, small.Text) {
		t.Fatalf("a smaller page: %q", small.Text)
	}
	// Another view, or a list that changed, is another read.
	for _, args := range []map[string]any{{"cursor": first.Next, "presets": true}, {"cursor": first.Next, "view": "tail"},
		{"cursor": first.Next, "machine_id": "box"}, {"cursor": first.Next, "prefix": "s-"}} {
		if text, failed := a2aTool(t, s, from.Ref, "a2a_sessions", args); !failed || !strings.Contains(text, "cursor expired") {
			t.Errorf("%v: %s", args, text)
		}
	}
	h.setSession("box", "s-001", func(row *proto.Session) { row.Status = proto.StatusWorking })
	if text, failed := a2aTool(t, s, from.Ref, "a2a_sessions", map[string]any{"cursor": first.Next}); !failed || !strings.Contains(text, "cursor expired") {
		t.Fatalf("a cursor outlived the list it was cut from: %s", text)
	}
}

func TestA2ASessionsPagesPresetsWithTheComputersFirst(t *testing.T) {
	t.Parallel()
	s, h, _, _, from, _ := a2aFixture(t)
	atWork := a2aSwarm(h, h.clock.now)
	pages := listedPages(t, s, from.Ref, map[string]any{"presets": true})
	computers, sessions, _ := strings.Cut(pages[0].Text, "\n")
	var listed []a2aComputer
	if json.Unmarshal([]byte(computers), &listed) != nil || len(listed) != 2 || len(pages[0].Text) > 8<<10 {
		t.Fatalf("page 1 does not begin with the computers: %q", computers)
	}
	entries := listedAgents(t, sessions)
	for i, id := range atWork {
		if entries[i].Session != id {
			t.Fatalf("page 1, entry %d: %+v, want %s", i, entries[i], id)
		}
	}
	_, rest, _ := strings.Cut(listedText(pages), "\n")
	if got := len(listedAgents(t, rest)); got != 80 { // the 40 offline ones are left out
		t.Fatalf("listed %d sessions", got)
	}
}

// Who a session is asked for by id or prefix does not depend on whether the plain list has it, or on which page.
func TestA2ASessionsOnALaterPageAnswerByIDAndPrefix(t *testing.T) {
	t.Parallel()
	s, h, _, _, from, _ := a2aFixture(t)
	a2aSwarm(h, h.clock.now)
	first := listedPageOf(t, s, from.Ref, map[string]any{})
	for _, id := range []string{"s-117", "s-118"} { // offline and idle, the last of their kind
		if strings.Contains(first.Text, id) {
			t.Fatalf("%s is on page 1", id)
		}
		found := listedAgents(t, listedPageOf(t, s, from.Ref, map[string]any{"prefix": id}).Text)
		if len(found) != 1 || found[0].Session != id {
			t.Fatalf("prefix %s: %+v", id, found)
		}
	}
	h.setItems(proto.Item{Role: "assistant", Kind: proto.KindText, Text: "Done."})
	if text, failed := a2aTool(t, s, from.Ref, "a2a_read", map[string]any{"session_id": "s-117"}); failed || !strings.Contains(text, "Done.") {
		t.Fatalf("a2a_read: %s", text)
	}
	if out := a2aSendOK(t, s, from.Ref, map[string]any{"session_id": "s-118", "text": "Ready?"}); out.Delivery != "delivered" {
		t.Fatalf("a2a_send: %+v", out)
	}
}

// A list of at most 8 KiB is answered whole, as the array it was, in the same order.
func TestA2ASessionsAnswersAShortListWholeWorkingFirst(t *testing.T) {
	t.Parallel()
	s, h, _, _, from, _ := a2aFixture(t)
	row := func(id, status string) proto.Session {
		return proto.Session{SessionID: id, Status: status, Agent: "claude", Attached: true, UpdatedAt: h.clock.now,
			SourceKind: "runtime", Capabilities: &proto.SessionCapabilities{Send: true, StopCause: proto.StopIdle}}
	}
	h.mu.Lock()
	h.sessions["box"] = []proto.Session{row("a-ended", proto.StatusOffline), row("b-idle", proto.StatusIdle),
		row("c-blocked", proto.StatusBlocked), row("d-done", proto.StatusDone), row("e-working", proto.StatusWorking)}
	h.mu.Unlock()
	s.peers = listPeers{list: []any{map[string]string{"kind": "external", "session_id": "peer:reviewer", "status": "available"}}}

	for _, presets := range []bool{false, true} {
		text, failed := a2aTool(t, s, from.Ref, "a2a_sessions", map[string]any{"presets": presets})
		var list []listedAgent
		var err error
		if presets {
			var view struct{ Sessions []listedAgent }
			err, list = json.Unmarshal([]byte(text), &view), view.Sessions
		} else {
			err = json.Unmarshal([]byte(text), &list)
		}
		var got []string
		for _, e := range list {
			got = append(got, e.Session)
		}
		if want := []string{"c-blocked", "e-working", "b-idle", "d-done", "peer:reviewer"}; failed || err != nil || !slices.Equal(got, want) {
			t.Fatalf("presets %v: %v %s", presets, err, text)
		}
	}
}

// Most sessions of a day are offline, and few of those are anybody's peer again: a list leaves them out however it is
// asked for, prefix finds them, and the tool says so.
func TestA2ASessionsListsOfflineSessionsOnlyByPrefix(t *testing.T) {
	t.Parallel()
	s, h, _, _, from, to := a2aFixture(t)
	row := func(id, status string, at time.Time) proto.Session {
		return proto.Session{SessionID: id, Status: status, Agent: "claude", UpdatedAt: at,
			Capabilities: &proto.SessionCapabilities{StopCause: proto.StopIdle}}
	}
	now := h.clock.now
	h.mu.Lock()
	h.sessions[to.Machine] = append(h.sessions[to.Machine], row("gone-offline", proto.StatusOffline, now),
		row("gone-interrupted", proto.StatusInterrupted, now), row("gone-last-week", proto.StatusOffline, now.Add(-7*24*time.Hour)))
	h.mu.Unlock()
	for _, args := range []map[string]any{{}, {"presets": true}, {"machine_id": to.Machine}, {"max_bytes": 4096}} {
		text, failed := a2aTool(t, s, from.Ref, "a2a_sessions", args)
		if failed || !strings.Contains(text, to.Session) || strings.Contains(text, "gone-") {
			t.Errorf("a2a_sessions %v: %s", args, text)
		}
	}
	var found []string
	for _, e := range listedAgents(t, listedPageOf(t, s, from.Ref, map[string]any{"prefix": "gone-"}).Text) {
		found = append(found, e.Session)
	}
	if want := []string{"gone-interrupted", "gone-offline"}; !slices.Equal(found, want) {
		t.Errorf("by prefix: %v, want %v", found, want)
	}
	if says := "Offline sessions of the last 24 hours show only with prefix, the start of a session_id."; !strings.Contains(prompts.Tool("a2a_sessions").Description, says) {
		t.Errorf("the tool does not say %q", says)
	}
}

// A list read in pieces starts with the computers, however long the sessions after them are, and asks each computer's
// launchers with the caller's authority.
func TestA2ASessionsBoundedListStartsWithTheComputers(t *testing.T) {
	t.Parallel()
	s, h, _, _, from, _ := a2aFixture(t)
	rows := make([]proto.Session, 200)
	for i := range rows {
		rows[i] = proto.Session{SessionID: fmt.Sprintf("s-%03d", i), Status: proto.StatusIdle, Agent: "claude", Attached: true,
			Title: strings.Repeat("t", 100), UpdatedAt: h.clock.now, SourceKind: "runtime",
			Capabilities: &proto.SessionCapabilities{Send: true, StopCause: proto.StopIdle}}
	}
	var mu sync.Mutex
	var asked []bool
	h.mu.Lock()
	h.sessions["box"] = rows
	h.presets = func(_ string, byMain bool) PresetList {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, byMain)
		return PresetList{Launchers: []string{"codex"}, Presets: []Preset{{Name: "review", Launcher: "codex"}}}
	}
	h.mu.Unlock()
	for _, main := range []bool{false, true} {
		h.main, asked = Ref{}, nil
		if main {
			h.main = from.Ref
		}
		text, failed := a2aTool(t, s, from.Ref, "a2a_sessions", map[string]any{"presets": true, "max_bytes": 4096})
		var page struct {
			Text string `json:"text"`
			Next string `json:"next_cursor"`
		}
		var computers []a2aComputer
		if failed || json.Unmarshal([]byte(text), &page) != nil {
			t.Fatalf("main %v: %s", main, text)
		}
		line, _, more := strings.Cut(page.Text, "\n")
		if !more || page.Next == "" || json.Unmarshal([]byte(line), &computers) != nil || len(computers) != 2 {
			t.Fatalf("main %v: the first piece does not start with the computers: %s", main, page.Text)
		}
		if want := []bool{main, main}; !slices.Equal(asked, want) {
			t.Errorf("main %v: launchers asked byMain %v", main, asked)
		}
	}
}
