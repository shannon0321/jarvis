package assistant

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/readsize"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// describeAgents is agents_list for a caller other than the main conversation, in its default size (describeAgentsFor).
func (s *Service) describeAgents(ctx context.Context, state, machine, query string, spaces ...string) string {
	space := ""
	if len(spaces) > 0 {
		space = spaces[0]
	}
	return s.describeAgentsFor(ctx, false, false, state, machine, query, space, readsize.ListPreview)
}

// openingPrompt is a discovered history's title as some sources give it: the whole first prompt, metadata and all.
func openingPrompt(i int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "{\n  \"request_id\": \"req-%04d\",\n  \"origin\": \"scheduler\",\n  \"labels\": [\"nightly\", \"cleanup\"]\n}\n", i)
	fmt.Fprintf(&b, "Review the nightly cleanup output for batch %d and summarise every failure.\n", i)
	for b.Len() < 2000 {
		b.WriteString("Read each log line, group the failures by cause, and list the files involved with their sizes.\n")
	}
	return b.String()
}

// externalFleet is three live Agents Persona manages and twelve view-only histories found from outside sources.
func externalFleet(t *testing.T) (*Service, []proto.Session) {
	s, f := newQuietService(t)
	setSettings(t, s, func(v *Settings) { v.Main = "conv1" })
	now := time.Now()
	working, unread, idle := boxAgent("live0001"), boxAgent("live0002"), boxAgent("live0003")
	working.Title, working.State, working.Status = "Fix the parser", proto.StateWorking, proto.StatusWorking
	unread.Title, unread.State = "Write the release notes", proto.StateUnread
	idle.Title = "Tidy the build scripts"
	for _, c := range []*proto.Session{&working, &unread, &idle} {
		c.StartedByPersona, c.Capabilities = true, &proto.SessionCapabilities{Read: true, Send: true, Terminal: true}
	}
	rows := []proto.Session{working, unread, idle}
	sources := []string{"codex_history", proto.SourceClaudeDesktop, proto.SourceClaudeBg, proto.SourceClaudeTerminal, proto.SourceRuntime, "sample_history"}
	for i := range 12 {
		c := boxAgent(fmt.Sprintf("hist%04d", i))
		c.Title, c.SourceKind, c.SourceInstanceID = openingPrompt(i), sources[i%len(sources)], "inst"
		c.Capabilities = &proto.SessionCapabilities{Read: true}
		c.ReadOnlyReason = "found in another program's history: Persona did not start it and cannot send to it; open it in that program to continue"
		c.UpdatedAt = now.Add(-time.Duration(i) * time.Minute)
		switch i % 3 {
		case 0:
			c.State = proto.StateUnread
		case 1:
			c.Status, c.State = proto.StatusOffline, proto.StateOffline
		}
		rows = append(rows, c)
	}
	f.setSessions("box", rows...)
	onBoxTask(t, s, "live0001", "", false)
	return s, rows
}

// The default list leaves out the outside histories nobody works in, says so in one line, and lists them, each under
// a one-line title and a short view-only mark, when asked: include_external, state all or a search.
func TestAgentsListHidesExternalViewOnlyHistoriesUnlessAsked(t *testing.T) {
	s, rows := externalFleet(t)
	list := func(args map[string]any) string {
		t.Helper()
		out, err := runJSON(t, s, "conv1", "agents_list", args)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	const hint = "(+12 external view-only histories hidden: include_external=true lists them)"
	out := list(nil)
	for _, c := range rows {
		if shown := strings.Contains(out, "session_id="+c.SessionID+" "); shown != (c.SourceKind == "") {
			t.Errorf("default list: %s shown=%v\n%s", c.SessionID, shown, out)
		}
	}
	if !strings.Contains(out, hint) {
		t.Errorf("no hint for the hidden histories:\n%s", out)
	}
	t.Logf("default agents_list: %d bytes", len(out))
	for _, args := range []map[string]any{{"include_external": true}, {"state": "all"}, {"query": "nightly cleanup"}} {
		out := list(args)
		if strings.Contains(out, "hidden") || strings.Contains(out, "request_id") || strings.Contains(out, "Persona did not start it") {
			t.Errorf("%v: %s", args, out)
		}
		for i, c := range rows[3:] {
			line := lineOf(out, c.SessionID)
			title := fmt.Sprintf("] Review the nightly cleanup output for batch %d and summarise every failure. · ", i)
			if !strings.Contains(line, title) || !strings.Contains(line, " · view-only · ") || len(line) > 400 {
				t.Errorf("%v: row %s: %q", args, c.SessionID, line)
			}
		}
		t.Logf("agents_list %v: %d bytes", args, len(out))
	}
	if _, err := runJSON(t, s, "conv1", "agents_list", map[string]any{"kind": "conversations", "include_external": true}); err == nil {
		t.Error("include_external went with kind conversations")
	}
}

// An outside history stays in the default list while it is in the work at hand: it works, a card of it waits for the
// owner, or it is on an open to-do.
func TestAgentsListKeepsExternalHistoriesInTheWork(t *testing.T) {
	s, f := newQuietService(t)
	history := func(sid string) proto.Session {
		c := boxAgent(sid)
		c.SourceKind, c.Capabilities = "sample_history", &proto.SessionCapabilities{Read: true}
		return c
	}
	working, asking, onTodo, quiet := history("hist-work"), history("hist-card"), history("hist-todo"), history("hist-idle")
	working.Status, working.State = proto.StatusWorking, proto.StateWorking
	f.setSessions("box", working, asking, onTodo, quiet)
	f.hubCards = []proto.Interaction{{ID: "ix-1", MachineID: "box", SessionID: asking.SessionID, Kind: proto.IxPermission, ToolName: "Bash", Summary: "run the tests"}}
	onBoxTask(t, s, onTodo.SessionID, "", false)
	out := s.describeAgents(t.Context(), "", "", "")
	for _, c := range []proto.Session{working, asking, onTodo} {
		if lineOf(out, c.SessionID) == "" {
			t.Errorf("%s was hidden:\n%s", c.SessionID, out)
		}
	}
	if lineOf(out, quiet.SessionID) != "" || !strings.Contains(out, "(+1 external view-only histories hidden") {
		t.Errorf("the idle history was listed or not counted:\n%s", out)
	}
}
