package terminal

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/screen"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

const (
	codexAskMaxAge = 12 * time.Hour
	codexTailMax   = 8 << 20
	codexPagerGap  = 10 * time.Second
)

type Card struct {
	Interaction proto.Interaction
	Pane        string
	Ask         *transcript.CodexAsk
	Approval    *screen.CodexApprovalDialog
}

type CardSession struct {
	Kind, Pane, Cwd, Status string
	Rollout, Title          string
	Joined                  bool
}

type ApprovalReader interface {
	ReadApproval(context.Context, string) (*screen.CodexApprovalDialog, bool)
}

// Cards tracks the approvals and questions observed in Codex terminals.
// Its zero value is ready for the first session snapshot.
type Cards struct {
	mu        sync.Mutex
	tails     map[string]*questionTail
	held      map[string]time.Time
	heldIn    map[string]string
	dismissed map[string]dismissedCard
	approvals map[string]bool
	pagerAt   map[string]time.Time
}

// Collect combines current rollout questions with the approval on each blocked terminal.
func (c *Cards) Collect(ctx context.Context, agents map[string]CardSession, all bool, now time.Time, hold time.Duration, screen ApprovalReader) []Card {
	if all {
		c.forget(agents, now, hold)
	}
	var out []Card
	for id, a := range agents {
		path, title := a.Rollout, a.Title
		if title == "" {
			title = filepath.Base(a.Cwd)
		}
		waiting := false
		for _, ask := range c.OpenQuestions(id, path) {
			if ask.Async && !ask.At.IsZero() && now.Sub(ask.At) > codexAskMaxAge {
				continue
			}
			if a.Joined && !ask.Async {
				continue
			}
			waiting = waiting || !ask.Async
			out = append(out, Card{Interaction: askCard(id, a, title, ask, now), Pane: a.Pane, Ask: &ask})
		}
		if waiting || a.Joined || a.Status != proto.StatusBlocked {
			// Only clear the cached approval bit without reading the screen when the host is no longer blocked or
			// the thread is joined on its app-server; an open rollout question alone must not drop a visible TUI approval.
			if all && (a.Joined || a.Status != proto.StatusBlocked) {
				c.SetApproval(id, false)
			}
			continue
		}
		d, read := screen.ReadApproval(ctx, a.Pane)
		if d != nil {
			if all {
				c.SetApproval(id, true)
			}
			out = append(out, Card{Interaction: approvalCard(id, a, title, d, now), Pane: a.Pane, Approval: d})
		} else if read {
			if all {
				c.SetApproval(id, false)
			}
			c.approvalGone(id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Interaction.CreatedAt.Before(out[j].Interaction.CreatedAt) })
	return out
}

// Visible applies outstanding phone answers and dismissals to an observed card list.
func (c *Cards) Visible(cards []proto.Interaction, now time.Time) []proto.Interaction {
	c.mu.Lock()
	defer c.mu.Unlock()
	var visible []proto.Interaction
	for _, ix := range cards {
		if d, gone := c.dismissed[ix.ID]; gone {
			d.seen = now
			c.dismissed[ix.ID] = d
			continue
		}
		if !now.Before(c.held[ix.ID]) {
			visible = append(visible, ix)
		}
	}
	return visible
}

// ReservePagerDismissal limits attempts to reveal an approval hidden by the pager.
func (c *Cards) ReservePagerDismissal(pane string, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if now.Sub(c.pagerAt[pane]) <= codexPagerGap {
		return false
	}
	if c.pagerAt == nil {
		c.pagerAt = map[string]time.Time{}
	}
	c.pagerAt[pane] = now
	return true
}

// questionTail reads one rollout's new lines into its open questions.
type questionTail struct {
	path string
	off  int64
	part []byte // a line not ended yet
	skip bool   // the first read started inside a line: drop it
	asks transcript.CodexAsks
}

// forget drops the rollouts of sessions no longer live.
func (c *Cards) forget(live map[string]CardSession, now time.Time, hold time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id := range c.tails {
		if _, ok := live[id]; !ok {
			delete(c.tails, id)
		}
	}
	for id, until := range c.held {
		if now.After(until) {
			delete(c.held, id)
			delete(c.heldIn, id)
		}
	}
	// A card handed back stays the computer's while Codex asks it; once it has been off the list for codexHold (a
	// screen read can fail now and then), the same approval asked again is a new one and goes to the phone (#3766).
	for id, d := range c.dismissed {
		if now.Sub(d.seen) > hold {
			delete(c.dismissed, id)
		}
	}
}

// dismissedCard is a card handed back to the computer: its session, and when it was last listed.
type dismissedCard struct {
	session string
	seen    time.Time
}

// approvalGone forgets the approval cards handed back or answered in a session whose screen was just read with no
// approval on it: the dialog is gone, so the same approval asked again is a new one and is listed at once (#3766,
// #4585). An answered approval needs no hold for its rollout: codexApprove saw the dialog leave before it said done.
func (c *Cards) approvalGone(session string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, d := range c.dismissed {
		if d.session == session && strings.HasPrefix(id, "cxa_") {
			delete(c.dismissed, id)
		}
	}
	for id, s := range c.heldIn {
		if s == session && strings.HasPrefix(id, "cxa_") {
			delete(c.held, id)
			delete(c.heldIn, id)
		}
	}
}

func (c *Cards) Hold(session, id string, until time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.held == nil {
		c.held, c.heldIn = map[string]time.Time{}, map[string]string{}
	}
	c.held[id] = until
	c.heldIn[id] = session
}

func (c *Cards) Dismiss(session, id string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dismissed == nil {
		c.dismissed = map[string]dismissedCard{}
	}
	c.dismissed[id] = dismissedCard{session: session, seen: now}
}

// asks reads what the session's rollout added since last time and returns its open questions.
func (c *Cards) OpenQuestions(id, path string) []transcript.CodexAsk {
	if path == "" {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tails == nil {
		c.tails = map[string]*questionTail{}
	}
	t := c.tails[id]
	if t == nil || t.path != path {
		t = &questionTail{path: path, off: -1}
		c.tails[id] = t
	}
	t.read()
	return t.asks.Open()
}

// HasBlockingAsk reports whether the session's rollout currently holds an open non-async question.
func (c *Cards) HasBlockingAsk(id, path string) bool {
	for _, ask := range c.OpenQuestions(id, path) {
		if !ask.Async {
			return true
		}
	}
	return false
}

func (c *Cards) SetApproval(id string, on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !on {
		delete(c.approvals, id)
		return
	}
	if c.approvals == nil {
		c.approvals = map[string]bool{}
	}
	c.approvals[id] = true
}

func (c *Cards) HasApproval(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.approvals[id]
}

func (t *questionTail) read() {
	f, err := os.Open(t.path)
	if err != nil {
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return
	}
	if t.off < 0 || st.Size() < t.off { // first read, or the file was replaced
		start := max(0, st.Size()-codexTailMax)
		*t = questionTail{path: t.path, off: start, skip: start > 0}
	}
	if st.Size() == t.off {
		return
	}
	if _, err := f.Seek(t.off, io.SeekStart); err != nil {
		return
	}
	buf, err := io.ReadAll(io.LimitReader(f, st.Size()-t.off))
	if err != nil {
		return
	}
	t.off += int64(len(buf))
	data := append(t.part, buf...)
	for {
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			break
		}
		if t.skip {
			t.skip = false
		} else {
			t.asks.Feed(data[:i])
		}
		data = data[i+1:]
	}
	t.part = append([]byte(nil), data...)
}

// askCard is the question card of an open call. Its id changes with the questions still open (a reply may answer
// one of several), so an answered one never carries over.
func askCard(session string, a CardSession, title string, ask transcript.CodexAsk, now time.Time) proto.Interaction {
	key := session + "\x00" + ask.CallID
	tool := "request_user_input"
	if ask.Async {
		tool = "request_user_input_async"
	}
	ix := proto.Interaction{
		SessionID: session, SessionTitle: title, Cwd: a.Cwd, Kind: proto.IxQuestion, CreatedAt: ask.At.UTC(),
		ExpiresAt: now.Add(24 * time.Hour).UTC(), ToolName: tool, ToolUseID: ask.CallID, Agent: a.Kind,
	}
	for _, q := range ask.Questions {
		key += fmt.Sprintf("\x00%d", q.Index)
		options := q.Options
		if options == nil {
			options = []proto.QuestionOption{}
		}
		ix.Questions = append(ix.Questions, proto.Question{Question: q.Question, Header: q.Header, Options: options})
	}
	if ix.CreatedAt.IsZero() {
		ix.CreatedAt = now.UTC()
	}
	ix.ID = "cxq_" + CardHash(key)
	return ix
}

// approvalCard is the permission card of an approval on screen: the command (or the edits, the permissions) asked
// about, Codex's reason, and what its "always" option would allow.
func approvalCard(session string, a CardSession, title string, d *screen.CodexApprovalDialog, now time.Time) proto.Interaction {
	tool, summary := "Bash", d.Command
	switch {
	case strings.Contains(d.Title, "edits"):
		tool, summary = "Edit", d.Detail
	case strings.Contains(d.Title, "permissions"):
		tool, summary = "权限", d.Detail
	case summary == "":
		tool, summary = "Codex", strings.TrimSpace(d.Title+"\n"+d.Detail)
	}
	input, _ := json.Marshal(map[string]string{"title": d.Title, "command": d.Command, "detail": d.Detail})
	return proto.Interaction{
		ID: "cxa_" + CardHash(session+"\x00"+d.Rev), SessionID: session, SessionTitle: title, Cwd: a.Cwd,
		Kind: proto.IxPermission, CreatedAt: now.UTC(), ExpiresAt: now.Add(24 * time.Hour).UTC(),
		ToolName: tool, ToolInput: input, Summary: summary, Reason: d.Reason, AlwaysLabel: alwaysLabel(d), Agent: a.Kind,
	}
}

var startsWithRE = lazyre.New("start with `(.+)`")

// alwaysLabel says in the app's words what the approval's "don't ask again" option allows, "" when it has none.
func alwaysLabel(d *screen.CodexApprovalDialog) string {
	if o := d.Role(screen.RoleSession); o != nil {
		l := strings.ToLower(o.Label)
		switch {
		case strings.Contains(l, "these files"):
			return "本会话不再问这些文件"
		case strings.Contains(l, "host"):
			return "本会话都允许访问这个主机"
		case strings.Contains(l, "permissions"):
			return "本会话都给这些权限"
		}
		return "本会话不再问这个命令"
	}
	if o := d.Role(screen.RoleAlways); o != nil {
		if m := startsWithRE.FindStringSubmatch(o.Label); m != nil {
			return "以后不再问以 " + m[1] + " 开头的命令"
		}
		return "以后都允许访问这个主机"
	}
	return ""
}

func CardHash(s string) string { return harness.ShortHash(s) }
