package imessage

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/connector"
)

// "Hand to Persona" (#528; the user, 2026-11-03: iMessage's texts may go to AI like Feishu's): while the switch is on, the
// Mac's real conversations (KeepContacts): unread ones go into
// the inbox (connector.Inbox, triaged like Feishu's), and the assistant reads them (ReadTools). Codes are masked in
// all of it. Off: none of it — nothing is read for Persona, the tools are gone; what the hub kept stays until the
// user deletes it (extmgr/imessage.go).

// SetAI turns "Hand to Persona" on or off (the hub keeps the choice).
func (c *Remote) SetAI(on bool) {
	c.ai.Store(on)
	if !on {
		c.inboxMu.Lock()
		c.things, c.contexts = nil, map[string]string{}
		c.inboxMu.Unlock()
	}
}

// AI says whether the messages go to Persona.
func (c *Remote) AI() bool { return c.ai.Load() }

// zone is the user's time zone (the hub sets Zone); never the machine's, which for a hub is UTC.
func (c *Remote) zone() *time.Location {
	if c.Zone != nil {
		if z := c.Zone(); z != nil {
			return z
		}
	}
	return time.UTC
}

// lineText is a message as one line of text: what it says, what it answers, what it carries.
func lineText(m Message) string {
	switch {
	case m.Kind == "event":
		return m.Text
	case m.Unsent:
		return "（撤回了一条消息）"
	case m.Undecoded:
		return "[无法显示的消息]"
	}
	text := m.Text
	for _, a := range m.Attachments {
		text = strings.TrimSpace(text + " " + a.describe())
	}
	if m.ReplyTo != "" {
		text = "回复「" + m.ReplyTo + "」：" + text
	}
	return text
}

func (a Attachment) describe() string {
	switch a.Kind {
	case "image":
		return "[图片]"
	case "video":
		return "[视频]"
	case "audio":
		return "[语音]"
	}
	if a.Name != "" {
		return "[文件 " + a.Name + "]"
	}
	return "[文件]"
}

// Collect is connector.Inbox: the conversations Watch last saw (unread ones open or add to an item; one read
// elsewhere or answered closes it).
func (c *Remote) Collect(context.Context) ([]connector.InboxThing, error) {
	if !c.AI() {
		return nil, nil
	}
	c.inboxMu.Lock()
	defer c.inboxMu.Unlock()
	return slices.Clone(c.things), nil
}

var errNoReply = errors.New("在「信息」里回复：Persona 不替你发信息")

// Reply: Persona does not send messages (the item's "Reply in Messages" opens Messages with the number).
func (c *Remote) Reply(context.Context, connector.InboxReply) error { return errNoReply }

// How often Watch looks at the Mac for new messages, how many conversations it looks at, and how many of a
// conversation's last messages go to the inbox (triage and drafting).
var (
	watchPoll    = 2 * time.Minute
	watchChats   = 30
	contextLines = 15
)

// Watch is connector.Events: every couple of minutes it lists the newest conversations, keeps the inbox's things
// from them. A Mac that does not answer is waited for (the
// status says why), so the hub does not restart and log this every few minutes.
func (c *Remote) Watch(ctx context.Context, changed func(connector.Scope)) error {
	for {
		if c.AI() && c.Status(ctx).State == connector.StateOK {
			c.look(ctx, changed)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(watchPoll):
		}
	}
}

func (c *Remote) look(ctx context.Context, changed func(connector.Scope)) {
	things, newest, err := c.rows(ctx)
	if err != nil {
		return
	}
	c.inboxMu.Lock()
	same := slices.EqualFunc(things, c.things, func(a, b connector.InboxThing) bool {
		return a.Thread == b.Thread && a.Last == b.Last && a.Read == b.Read && a.Done == b.Done
	})
	c.newest = newest
	if c.AI() {
		c.things = things
	}
	c.inboxMu.Unlock()
	if !same {
		changed(connector.ScopeInbox)
	}
}

// rows are the inbox's things of the newest conversations, those of the last week, and when the newest one moved:
// what the watch keeps for Collect.
func (c *Remote) rows(ctx context.Context) ([]connector.InboxThing, time.Time, error) {
	var page ChatsPage
	if err := c.read(ctx, "connector.chats", map[string]any{"id": ID, "limit": watchChats, "keep": KeepContacts}, &page); err != nil {
		return nil, time.Time{}, err
	}
	var newest time.Time
	var things []connector.InboxThing
	for _, chat := range page.Chats {
		if chat.Last.After(newest) {
			newest = chat.Last
		}
		if time.Since(chat.Last) > 7*24*time.Hour {
			continue
		}
		things = append(things, c.thing(ctx, chat))
	}
	return things, newest, nil
}

// thing is a conversation as the inbox sees it; an unread one carries its last messages for triage.
func (c *Remote) thing(ctx context.Context, chat Chat) connector.InboxThing {
	last := strconv.FormatInt(chat.Last.UnixNano(), 10)
	t := connector.InboxThing{Thread: chat.ID, Kind: "dm", Title: chat.Name, Sender: chat.Name, Preview: MaskCodes(chat.Preview),
		At: chat.Last, Last: last, ReplyTo: "在「信息」里回复（Persona 不替你发）", Tier: connector.TierAction,
		Tags: []connector.Tag{{Key: connector.TagChat, Value: chat.ID, Name: chat.Name}}}
	if chat.Group {
		t.Kind, t.Label, t.Tier = "group", "群聊", connector.TierFYI
		if s, _, ok := strings.Cut(t.Preview, "："); ok {
			t.Sender = s
		}
	}
	if !chat.Group && len(chat.Members) == 1 {
		t.OpenURL = "sms:" + chat.Members[0].Handle
	}
	switch {
	case chat.FromMe:
		t.Done = connector.DoneReplied
	case chat.Unread == 0:
		t.Read = true
	default:
		t.Context = c.context(ctx, chat.ID, last)
	}
	return t
}

// context is a conversation's last messages as text, read once for each newest message.
func (c *Remote) context(ctx context.Context, chat, last string) string {
	key := chat + "\n" + last
	c.inboxMu.Lock()
	text, ok := c.contexts[key]
	c.inboxMu.Unlock()
	if ok {
		return text
	}
	var page MessagesPage
	if err := c.read(ctx, "connector.older", map[string]any{"id": ID, "chat": chat, "limit": contextLines, "keep": KeepContacts}, &page); err != nil {
		return ""
	}
	text = c.transcript(page.Messages)
	c.inboxMu.Lock()
	if len(c.contexts) > 200 {
		c.contexts = map[string]string{}
	}
	c.contexts[key] = text
	c.inboxMu.Unlock()
	return text
}

// transcript is messages as the models read them: "Name (10-30 08:00): …", codes masked.
func (c *Remote) transcript(msgs []Message) string {
	var b strings.Builder
	for _, m := range msgs {
		who := "me"
		if !m.FromMe {
			who = "someone"
			if m.Sender != nil {
				who = m.Sender.shown()
			}
		}
		if m.Kind == "event" {
			who = "(group)"
		}
		fmt.Fprintf(&b, "%s (%s): %s\n", who, m.At.In(c.zone()).Format("01-02 15:04"), MaskCodes(lineText(m)))
	}
	return strings.TrimSpace(b.String())
}
