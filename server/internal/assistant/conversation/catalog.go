package conversation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// Find resolves an ID or a unique prefix within the requested space. A nil space searches all spaces.
func (d *Domain) Find(ctx context.Context, id string, in *string, includeArchived bool) (proto.Session, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return proto.Session{}, errors.New("id is required")
	}
	machine, _ := d.catalog.AssistantRoute(ctx)
	eligible := func(c proto.Session) bool {
		return c.Assistant && !c.IsDeleted() && (includeArchived || !c.Archived) &&
			(in == nil || d.catalog.ConversationSpace(c) == *in)
	}
	if c, ok := d.catalog.ListedConversation(machine, id); ok && eligible(c) && !c.HiddenByDirectory() {
		return c, nil
	}
	list, err := d.catalog.ConversationSessions(ctx, machine)
	if errors.Is(err, d.noDevice) {
		return proto.Session{}, errors.New("the assistant's machine is not configured")
	}
	if err != nil {
		return proto.Session{}, err
	}
	var found []proto.Session
	for _, c := range list {
		if !eligible(c) {
			continue
		}
		if c.MachineID == "" {
			c.MachineID = machine
		}
		if c.SessionID == id {
			return c, nil
		}
		if len(id) >= 8 && strings.HasPrefix(c.SessionID, id) {
			found = append(found, c)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return proto.Session{}, fmt.Errorf("no conversation %q (agents_list kind conversations has the ids)", id)
	}
	return proto.Session{}, fmt.Errorf("%q is the start of %d conversations: give more of the id", id, len(found))
}

// list excludes room conversations and keeps Main's preview private from room callers.
func (d *Domain) list(ctx context.Context, room, withArchived bool, space string) (list []proto.Session, main string) {
	machine, main := d.catalog.AssistantRoute(ctx)
	all, _ := d.catalog.ConversationSessions(ctx, machine) // none on no machine
	origin := d.extension.ConversationOrigins()
	for _, c := range all {
		if room && c.SessionID == main {
			continue
		}
		if c.Assistant && !c.IsDeleted() && d.catalog.ConversationSpace(c) == space && (withArchived || !c.Archived) &&
			origin(c.SessionID) != proto.OriginRoom { // a shared chat's is not listed: its place is the chat
			list = append(list, c)
		}
	}
	return list, main
}

func (d *Domain) ToolList(ctx context.Context, self, space string, room bool, args json.RawMessage) (string, error) {
	var a struct {
		Query           string `json:"query"`
		IncludeArchived bool   `json:"include_archived"`
		Limit           int    `json:"limit"`
	}
	_ = json.Unmarshal(args, &a)
	if a.Limit <= 0 {
		a.Limit = 30
	}
	a.Limit = min(a.Limit, 100)
	list, main := d.list(ctx, room, a.IncludeArchived, space)
	sort.SliceStable(list, func(i, j int) bool { return list[i].UpdatedAt.After(list[j].UpdatedAt) })
	q := strings.ToLower(strings.TrimSpace(a.Query))
	loc := d.catalog.ConversationLocation(ctx)
	var b strings.Builder
	n := 0
	for _, c := range list {
		name := d.catalog.ConversationName(c, main)
		if q != "" && !strings.Contains(strings.ToLower(name+"\n"+c.LastText), q) {
			continue
		}
		if n >= a.Limit {
			n++
			continue
		}
		n++
		var marks []string
		if c.SessionID == main {
			marks = append(marks, "main")
		}
		if c.SessionID == self {
			marks = append(marks, "this conversation")
		}
		if c.Status == proto.StatusWorking || c.Starting {
			marks = append(marks, "running")
		}
		if c.Archived {
			marks = append(marks, "archived")
		}
		if c.Agent == "codex" {
			marks = append(marks, "codex")
		}
		fmt.Fprintf(&b, "- %s 「%s」", c.SessionID, name) // i18n-ignore: preserve the tool output’s bracket punctuation
		if len(marks) > 0 {
			fmt.Fprintf(&b, " [%s]", strings.Join(marks, ", "))
		}
		if c.Tags != nil && len(*c.Tags) > 0 {
			fmt.Fprintf(&b, " · tags: %s", strings.Join(*c.Tags, ", "))
		}
		if !c.UpdatedAt.IsZero() {
			fmt.Fprintf(&b, " · last active %s (%s)", c.UpdatedAt.In(loc).Format("01-02 15:04"), textfmt.Ago(c.UpdatedAt))
		}
		if t := textfmt.OneLine(c.LastText); t != "" {
			fmt.Fprintf(&b, "\n  last: %s", textfmt.Clip(t, 160))
		}
		b.WriteString("\n")
	}
	if n == 0 {
		var filters []string
		if q != "" {
			filters = append(filters, fmt.Sprintf("query %q", a.Query))
		}
		if len(filters) > 0 {
			return "No conversation matches " + strings.Join(filters, " and ") + ".", nil
		}
		return "No conversations.", nil
	}
	head := fmt.Sprintf("%d conversation(s), newest activity first", n)
	if !a.IncludeArchived {
		head += " (archived ones left out)"
	}
	if n > a.Limit {
		head += fmt.Sprintf("; the first %d", a.Limit)
	}
	return head + ":\n" + b.String(), nil
}
