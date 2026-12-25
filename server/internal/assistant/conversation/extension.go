package conversation

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/sdk/go/wire"
	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/bus"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

const (
	conversationsLimit     = 50
	conversationsLimitMost = 200
	messagesLimit          = 200
	messagesLimitMost      = 500
	// messagesScanPages bounds how many of the node's pages (500 items each) one call reads: a long conversation is
	// scanned over several calls, each returning next_seq.
	messagesScanPages = 8
)

// slashCommandRe is a message that is only a slash command (/compact, /clear, /model x…): an instruction to the
// tool, not the user's words.
var slashCommandRe = lazyre.New(`^/[A-Za-z][\w:-]*(\s[^\n]*)?$`)

func InvalidParams(method, message string) error {
	return &rpc.Error{Code: bus.CodeInvalidParams, Message: method + ": " + message}
}

func parseTimeParam(method, name, v string, required bool) (time.Time, error) {
	if v == "" {
		if required {
			return time.Time{}, InvalidParams(method, name+" is required (an RFC 3339 time)")
		}
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return time.Time{}, InvalidParams(method, name+" must be an RFC 3339 time")
	}
	return t, nil
}

// ownConversations are the assistant's conversations the reading extension may read (extensionHidesConversation,
// scene 6: by each conversation's categories and the extension's grant; a plain read, with no extension named, is a
// third party's with none), no guest's.
func (d *Domain) ownConversations(ctx context.Context, archived bool) ([]proto.Session, string, error) {
	machine, main := d.catalog.AssistantRoute(ctx)
	if machine == "" {
		return nil, "", nil
	}
	all, err := d.catalog.ConversationSessions(ctx, machine)
	if err != nil {
		return nil, "", ReadError(err, d.noDevice)
	}
	var out []proto.Session
	for _, c := range all {
		if !c.Assistant || c.IsDeleted() || c.Archived && !archived || !d.extension.CanReadConversation(ctx, c) {
			continue
		}
		out = append(out, c)
	}
	return out, main, nil
}

func ReadError(err, noDevice error) error {
	var re *rpc.Error
	switch {
	case errors.Is(err, apierr.ErrOffline), errors.Is(err, rpc.ErrClosed), errors.As(err, &re) && re.Code == assistantwire.CodeMachineOffline:
		return &rpc.Error{Code: assistantwire.CodeMachineOffline, Message: "the assistant's computer is not connected"}
	case errors.Is(err, noDevice):
		return &rpc.Error{Code: assistantwire.CodeMachineOffline, Message: "the assistant's computer is not set up"}
	}
	return err
}

func (d *Domain) ExtensionConversations(ctx context.Context, p assistantwire.AssistantConversationsParams) (assistantwire.AssistantConversationsResult, error) {
	m := assistantwire.MethodAssistantConversations
	out := assistantwire.AssistantConversationsResult{Items: []assistantwire.AssistantConversation{}}
	since, err := parseTimeParam(m, "since", p.Since, true)
	if err != nil {
		return out, err
	}
	until, err := parseTimeParam(m, "until", p.Until, false)
	if err != nil {
		return out, err
	}
	if p.Limit < 0 || p.Limit > conversationsLimitMost || p.Offset < 0 {
		return out, InvalidParams(m, fmt.Sprintf("limit is 0 to %d, offset nonnegative", conversationsLimitMost))
	}
	if p.Limit == 0 {
		p.Limit = conversationsLimit
	}
	list, main, err := d.ownConversations(ctx, p.IncludeArchived)
	if err != nil {
		return out, err
	}
	originOf := d.extension.ConversationOrigins()
	var hits []assistantwire.AssistantConversation
	for _, c := range list {
		if c.UpdatedAt.Before(since) {
			continue
		}
		started := d.extension.ConversationStarted(c.SessionID)
		if !until.IsZero() && !started.IsZero() && !started.Before(until) {
			continue
		}
		e := assistantwire.AssistantConversation{ID: c.SessionID, Title: ExplicitTitle(c), Main: c.SessionID == main, Archived: c.Archived,
			Origin: c.Origin, Updated: c.UpdatedAt}
		if e.Origin == "" {
			e.Origin = cmp.Or(originOf(c.SessionID), "user")
		}
		if !started.IsZero() {
			e.Started = &started
		}
		hits = append(hits, e)
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].Updated.After(hits[j].Updated) })
	out.Total = len(hits)
	if p.Offset < len(hits) {
		end := min(p.Offset+p.Limit, len(hits))
		out.Items = hits[p.Offset:end]
		if end < len(hits) {
			out.NextOffset = &end
		}
	}
	return out, nil
}

// ExplicitTitle returns the named title, excluding the node's defaults.
func ExplicitTitle(c proto.Session) string {
	if t := strings.TrimSpace(c.Title); t != "" && t != "Claude Code" && t != path.Base(c.Cwd) {
		return t
	}
	return ""
}

func (d *Domain) ExtensionMessages(ctx context.Context, p assistantwire.AssistantMessagesParams) (assistantwire.AssistantMessagesResult, error) {
	m := assistantwire.MethodAssistantMessages
	out := assistantwire.AssistantMessagesResult{Messages: []assistantwire.AssistantMessage{}}
	machine, _ := d.catalog.AssistantRoute(ctx)
	if stop, err := d.extension.CheckExtensionConversation(ctx, machine, p.ID); stop || err != nil {
		return out, err
	}
	if strings.TrimSpace(p.ID) == "" {
		return out, InvalidParams(m, "id is required")
	}
	since, err := parseTimeParam(m, "since", p.Since, false)
	if err != nil {
		return out, err
	}
	until, err := parseTimeParam(m, "until", p.Until, false)
	if err != nil {
		return out, err
	}
	if p.Limit < 0 || p.Limit > messagesLimitMost || p.AfterSeq != nil && *p.AfterSeq < 0 {
		return out, InvalidParams(m, fmt.Sprintf("limit is 0 to %d, after_seq nonnegative", messagesLimitMost))
	}
	if p.Limit == 0 {
		p.Limit = messagesLimit
	}
	list, _, err := d.ownConversations(ctx, true)
	if err != nil {
		return out, err
	}
	var c *proto.Session
	for i := range list {
		if list[i].SessionID == p.ID {
			c = &list[i]
			break
		}
	}
	if c == nil {
		return out, &rpc.Error{Code: assistantwire.CodeConversationNotFound, Message: m + ": no conversation " + p.ID + " in the assistant's own space"}
	}
	after := 0
	if p.AfterSeq != nil {
		after = *p.AfterSeq
	}
	for range messagesScanPages {
		page, err := d.transcript.ReadConversation(ctx, c.MachineID, c.SessionID, ReadWindow{AfterSeq: &after})
		if err != nil {
			return out, ReadError(err, d.noDevice)
		}
		more := page.MoreAfter
		for _, it := range page.Items {
			if it.Seq <= after { // a node that does not page by after_seq answers everything
				continue
			}
			after = it.Seq
			if !until.IsZero() && !it.TS.IsZero() && !it.TS.Before(until) {
				return out, nil // in time order: nothing more in range
			}
			if !since.IsZero() && it.TS.Before(since) {
				continue
			}
			msg, ok := ExtensionMessage(it)
			if !ok {
				continue
			}
			out.Messages = append(out.Messages, msg)
			if len(out.Messages) == p.Limit {
				next := after
				out.NextSeq = &next
				return out, nil
			}
		}
		if !more || len(page.Items) == 0 {
			return out, nil
		}
	}
	next := after // scanned as far as one call goes: more on the next
	out.NextSeq = &next
	return out, nil
}

// ExtensionMessage is item as an extension reads it: the user's words or the assistant's reply; false for anything
// else (tools, thinking, notices, images, what Persona typed in for the model, another session's message, a slash
// command).
func ExtensionMessage(it proto.Item) (assistantwire.AssistantMessage, bool) {
	if it.Kind != proto.KindText {
		return assistantwire.AssistantMessage{}, false
	}
	msg := assistantwire.AssistantMessage{Seq: it.Seq, At: it.TS, Truncated: it.FullSize > 0}
	switch it.Role {
	case "user":
		if it.From != "" || it.Injected != nil || prompts.ItemSource(it) != nil || it.ClientMsgID == "" && !prompts.UserAuthoredContext(it.Text) && prompts.ParseInjected(it.Text) != nil {
			return msg, false
		}
		text := transcript.StripInjected(it.Text)
		if text == "" || slashCommandRe.MatchString(text) {
			return msg, false
		}
		msg.Role, msg.Text = "user", text
	case "assistant":
		text := strings.TrimSpace(wire.AssistantCardText(it.Text))
		if text == "" {
			return msg, false
		}
		msg.Role, msg.Text = "assistant", text
	default:
		return msg, false
	}
	return msg, true
}
