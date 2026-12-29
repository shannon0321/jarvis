package agents

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/a2aengine"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/readview"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// a2aListBytes is the most one answer of the plain session list holds (a2a_sessions without max_bytes, view, cursor or
// prefix). A longer list comes in pages, one entry a line, whose next_cursor starts with a2aListID.
const (
	a2aListBytes = 8 << 10
	a2aListID    = "list"
)

// Tool runs A2A tool name for the session ref that called it.
func (s *Domain) Tool(ctx context.Context, ref Ref, name string, args json.RawMessage) proto.ToolResult {
	cfg := s.config(ctx)
	if !a2aValidID(ref.Session) || !s.a2aMachineAllowed(ctx, cfg, ref.Machine) {
		return proto.TextResult(errA2AUnavailable.Error(), true)
	}
	row, listed := s.CallerSession(ctx, ref)
	if listed {
		if permission := devicewire.SourcePermissionFrom(ctx); permission.Matches(ref.Session, name, args) {
			permission.Session = row.SessionID
			ctx = devicewire.WithSourcePermission(ctx, permission)
		}
		ref.Session = row.SessionID
	} else if name == "a2a_send" || name == "a2a_create" {
		return proto.TextResult(s.missing(ref.Machine, errA2ANoCaller).Error(), true)
	}
	if !s.a2aAllowed(ctx, cfg, ref) {
		return proto.TextResult(errA2AUnavailable.Error(), true)
	}
	st, err := s.store()
	if err != nil {
		return proto.TextResult(i18n.English(err), true)
	}
	caller := SessionCaller(ref)
	caller.title = a2aSenderTitle(row)
	out, err := s.a2aToolCall(ctx, st, cfg, caller, name, args)
	if err != nil {
		if result, ok := contextpolicy.RefusalResult(err); ok {
			return result
		}
		return proto.TextResult(i18n.English(err), true)
	}
	if text, ok := out.(string); ok {
		// a2a_read: a conversation to read, as agent_read gives it.
		return proto.TextResult(text, false)
	}
	data, err := json.Marshal(out)
	if err != nil {
		return proto.TextResult(i18n.English(err), true)
	}
	return proto.TextResult(string(data), false)
}

func (s *Domain) a2aToolCall(ctx context.Context, st Store, cfg assistantwire.A2AConfig, c Caller, name string, args json.RawMessage) (any, error) {
	switch name {
	case "a2a_sessions":
		var a struct {
			readview.Window
			Prefix  string `json:"prefix"`
			Machine string `json:"machine_id"`
			Presets bool   `json:"presets"`
			Query   string `json:"query"`
		}
		if err := a2aDecode(args, &a); err != nil {
			return nil, err
		}
		if err := a.Validate(); err != nil {
			return nil, err
		}
		if a.Prefix != "" && a.Query != "" {
			return nil, errA2AInvalid
		}
		var scope readview.Scope
		bind := func() readview.Scope {
			return s.views.Bind(ctx, c.Ref.Machine+"\x00"+c.Ref.Session, name, cfg, a.Machine, a.Presets, a.Query, a.Prefix)
		}
		if a.Active() || a.Prefix != "" {
			scope = bind()
		}
		if a.Query != "" {
			var hits any = map[string]any{"hits": []any{}}
			var err error
			if s.peers != nil {
				hits, err = s.peers.PeerSearch(ctx, a.Query)
			}
			if !scope.Bound() {
				return hits, err
			}
			return s.page(a.Window, scope, hits, err)
		}
		sessions, err := s.a2aDiscoverAll(ctx, cfg, c.Ref, a.Machine, a.Prefix != "")
		if err != nil {
			return nil, err
		}
		if scope.Bound() && a.ID() != a2aListID {
			var lines []string
			for _, session := range sessions {
				raw, err := json.Marshal(session)
				if err != nil {
					return nil, err
				}
				var key struct {
					Session string `json:"session_id"`
				}
				if err := json.Unmarshal(raw, &key); err != nil {
					return nil, err
				}
				if strings.HasPrefix(key.Session, a.Prefix) {
					lines = append(lines, string(raw))
				}
			}
			slices.Sort(lines)
			if a.Presets {
				raw, err := json.Marshal(s.a2aComputers(ctx, cfg, c.Ref, a.Machine))
				if err != nil {
					return nil, err
				}
				lines = slices.Insert(lines, 0, string(raw)) // first, so a max_bytes cut never ends before them
			}
			return a.Project(strings.Join(lines, "\n"), scope, s.clock.Now())
		}
		var list any = sessions
		entries := sessions
		if a.Presets {
			computers := s.a2aComputers(ctx, cfg, c.Ref, a.Machine)
			list = map[string]any{"sessions": sessions, "computers": computers}
			entries = append([]any{computers}, sessions...)
		}
		if !scope.Bound() {
			raw, err := json.Marshal(list)
			if err != nil || len(raw) <= a2aListBytes {
				return list, err
			}
			scope = bind()
		}
		// A list over a2aListBytes, or a later page of one: the computers first, and pages that end between entries.
		lines := make([]string, len(entries))
		for i, entry := range entries {
			raw, err := json.Marshal(entry)
			if err != nil {
				return nil, err
			}
			lines[i] = string(raw)
		}
		data, now := strings.Join(lines, "\n"), s.clock.Now()
		a.Max = cmp.Or(a.Max, a2aListBytes)
		page, err := a.Slice(data, a2aListID, scope, now)
		if end := strings.LastIndexByte(page.Text, '\n') + 1; err == nil && page.Next != "" && end >= 4 {
			a.Max = end
			page, err = a.Slice(data, a2aListID, scope, now)
		}
		if err != nil {
			return nil, err
		}
		raw, err := json.Marshal(page)
		return string(raw), err
	case "a2a_read":
		var a struct {
			Ref
			readview.Window
			Turns int `json:"turns"`
		}
		if err := a2aDecode(args, &a); err != nil {
			return nil, err
		}
		if assistantwire.IsPeerAddress(a.Session) && s.peers != nil {
			data, err := s.peers.PeerRead(ctx, a.Session)
			if !a.Active() {
				return data, err
			}
			return s.page(a.Window, s.views.Bind(ctx, c.Ref.Machine+"\x00"+c.Ref.Session, name, cfg, a.Ref, a.Turns), data, err)
		}
		to, err := s.a2aPeer(ctx, cfg, a.Ref)
		if err != nil {
			return nil, err
		}
		return s.a2aRead(ctx, cfg, c.Ref, to, a.Turns, a.Window)
	case "a2a_send":
		var to struct {
			Session string `json:"session_id"`
		}
		if json.Unmarshal(args, &to) == nil && assistantwire.IsPeerAddress(to.Session) && s.peers != nil {
			todo, err := s.admission.ParentTask(ctx, c.Ref)
			if err != nil {
				return nil, err
			}
			return s.peers.PeerSend(ctx, c.Ref.Machine, c.Ref.Session, todo, s.visibility.Main(ctx, c.Ref), args)
		}
		return s.a2aSend(ctx, st, cfg, c, args)
	case "a2a_create":
		m, err := s.a2aCreate(ctx, st, cfg, c, args)
		if err != nil {
			return nil, err
		}
		return s.a2aCreateResult(ctx, st, m)
	}
	return nil, fmt.Errorf("%w: no A2A tool is called %s", errA2AInvalid, name)
}

// a2aPeer is the session an A2A call names: session_id on machine_id, or, without machine_id, on the one computer
// that lists it. Either way an alias the session went by names it too (a2aResolve).
func (s *Domain) a2aPeer(ctx context.Context, cfg assistantwire.A2AConfig, ref Ref) (Ref, error) {
	if !a2aValidID(ref.Session) || ref.Machine != "" && !a2aValidID(ref.Machine) {
		return Ref{}, fmt.Errorf("%w: give session_id", errA2AInvalid)
	}
	if ref.Machine != "" {
		return s.a2aResolve(ctx, cfg, ref), nil
	}
	var found []Ref
	var none error = errA2ANotFound
	for _, d := range s.machines.List(ctx) {
		if !s.a2aMachineAllowed(ctx, cfg, d.ID) {
			continue
		}
		if s.nodes.Unlisted(d.ID) {
			none = errA2AUnlisted
		}
		for _, sess := range s.a2aSessionsOn(ctx, d.ID) {
			if sess.SessionID == ref.Session || slices.Contains(sess.Aliases(), ref.Session) {
				found = append(found, Ref{d.ID, sess.SessionID})
				break
			}
		}
	}
	switch len(found) {
	case 0:
		return Ref{}, none
	case 1:
		return found[0], nil
	}
	machines := make([]string, len(found))
	for i, f := range found {
		machines[i] = f.Machine
	}
	return Ref{}, fmt.Errorf("%w: session_id %s is on more than one computer (%s): give machine_id", errA2AInvalid,
		ref.Session, strings.Join(machines, ", "))
}

type a2aSendArgs struct {
	Ref
	Text string `json:"text"`
}

// a2aSent is what a2a_send answers: the session the message went to and where its delivery stands.
type a2aSent struct {
	Ref
	InputID  string `json:"input_id,omitempty"`
	Title    string `json:"title,omitempty"`
	Launcher string `json:"launcher,omitempty"`
	// Delivery: delivered (in its conversation), delivering (handed to its computer, or resuming it), waiting (Persona
	// keeps trying: Note says why) or failed (Note says why).
	Delivery string `json:"delivery"`
	Note     string `json:"note,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// AgentSendReceipt names the operation and its confirmed assignment, when there is one.
func AgentSendReceipt(session proto.Session, inputID, delivery, todoID string) proto.WorkReceipt {
	if inputID == "" {
		return proto.WorkReceipt{}
	}
	return proto.WorkReceipt{V: 1, Tool: "agent_send", MachineID: session.MachineID, SessionID: session.SessionID,
		SessionTitle: textfmt.TitleLine(textfmt.ListLabel(session)), InputID: inputID, At: "input:" + inputID, Delivery: delivery, TodoID: todoID}
}

// DesktopSendReceipt reports per-input evidence from the desktop adapter.
func DesktopSendReceipt(session proto.Session, inputID string, input proto.InputReceipt, interactionHeld bool, err error, todoID string) (string, proto.WorkReceipt) {
	if session.SourceKind != proto.SourceClaudeDesktop || interactionHeld || inputID == "" {
		return "", proto.WorkReceipt{}
	}
	input = DeliveryEvidence(input, err)
	if input.State == "" {
		if err != nil {
			return "", proto.WorkReceipt{}
		}
		input.State = proto.InputUnconfirmed
	}
	if err != nil || input.State != proto.InputVisible && input.State != proto.InputAccepted {
		todoID = ""
	}
	r := AgentSendReceipt(session, inputID, input.State, todoID)
	r.Reason = input.Reason
	return prompts.InputReceiptNote(input) + ".", r
}

// SendFailureReceipt retains the original operation's identity without claiming an assignment.
func SendFailureReceipt(session proto.Session, inputID string, cause error, uncertain bool) proto.WorkReceipt {
	input := DeliveryEvidence(proto.InputReceipt{}, cause)
	if input.State == "" {
		input.State = "failed"
		if uncertain {
			input.State = proto.InputUnconfirmed
		}
	}
	r := AgentSendReceipt(session, inputID, input.State, "")
	r.Reason = input.Reason
	return r
}

// AnswerReceipt carries the session that received a native question answer.
// Native question answers have no transcript input ID.
func AnswerReceipt(session proto.Session, machine string, questions []proto.Question, answers map[string]string) string {
	var text strings.Builder
	text.WriteString("Answered for the user:")
	for _, question := range questions {
		fmt.Fprintf(&text, "\n- %s → %s", question.Question, answers[question.Question])
	}
	ref := Ref{Machine: machine, Session: session.SessionID}
	b, _ := json.Marshal(a2aSent{Ref: ref, Title: a2aTitle(session, ref), Launcher: session.Agent, Delivery: "delivered"})
	return text.String() + "\nPersona delivery: " + string(b)
}

// a2aAttempt bounds one delivery attempt, in the worker and in the a2a_send call that makes the first one.
const a2aAttempt = 20 * time.Second

func (s *Domain) a2aSend(ctx context.Context, st Store, cfg assistantwire.A2AConfig, c Caller, args json.RawMessage) (any, error) {
	var a a2aSendArgs
	if err := a2aDecode(args, &a); err != nil {
		return nil, err
	}
	if !a2aValidText(a.Text) {
		return nil, fmt.Errorf("%w: give text, at most %d characters", errA2AInvalid, a2aMaxText)
	}
	to, err := s.a2aPeer(ctx, cfg, a.Ref)
	if err != nil {
		return nil, err
	}
	if to == c.Ref {
		return nil, fmt.Errorf("%w: that is your own session", errA2AInvalid)
	}
	if !s.a2aAllowed(ctx, cfg, to) {
		return nil, errA2AUnavailable
	}
	sess, ok := s.a2aListed(ctx, to)
	if !ok {
		return nil, s.missing(to.Machine, errA2ANotFound)
	}
	if err := s.a2aReachable(ctx, to, sess, c.Owner); err != nil {
		return nil, err
	}
	if err := s.outbound.AllowSend(ctx, c.Ref); err != nil {
		return nil, err
	}
	text, err := s.judgeSend(ctx, st, c, to, a.Text)
	if err != nil {
		return nil, err
	}
	var m *message
	var old bool
	if err := s.dispatchInternal(ctx, c.Ref, to, sess, text, func(ctx context.Context) (a2aengine.Outcome, error) {
		var err error
		if m, old, err = s.a2aPost(ctx, st, c, to, a.Text, text); err != nil {
			return a2aengine.Outcome{}, err
		}
		if !old && !m.settled() {
			// The first attempt runs in this call, so the answer says how it went; the worker takes over from here. A
			// call cancelled meanwhile does not cut the attempt short, which would leave its outcome unknown.
			attempt, cancel := s.clock.WithTimeout(context.WithoutCancel(ctx), a2aAttempt)
			err := s.advanceSend(attempt, st, cfg, m)
			cancel()
			if err != nil {
				// The worker may have finished after the tool's claim expired.
				// Only a committed revision can answer for this request.
				if !errors.Is(err, errA2AConflict) {
					s.logf("A2A %s: %v", m.ID, err)
				}
				latest, readErr := decodeMessage(st.A2AGet(ctx, m.ID))
				if readErr != nil || latest == nil {
					return a2aengine.Outcome{}, err
				}
				m = latest
			} else if ctx.Err() != nil {
				if err := s.reportSend(ctx, st, m, proto.InputReceipt{}); err != nil {
					s.logf("A2A notice %s: %v", m.ID, err)
				}
			}
		}
		return a2aengine.Outcome{State: m.State, TaskID: m.ID}, nil
	}); err != nil {
		return nil, err
	}
	if m.State != a2aFailed {
		s.noteReply(m.source(), m.target())
		if s.peerReplied != nil {
			s.peerReplied(context.WithoutCancel(ctx), m.source(), m.target())
		}
	}
	s.Wake()
	out := a2aSent{Ref: to, Title: a2aTitle(sess, to), Launcher: sess.Agent, Delivery: "delivering"}
	switch m.State {
	case a2aDelivered:
		out.Delivery = "delivered"
	case a2aQueued:
		out.Delivery, out.Note = "waiting", textfmt.FirstNonEmpty(m.Why, "Persona delivers it shortly")
	case a2aFailed:
		out.Delivery, out.Note = "failed", m.Why
	}
	if m.Input.State != "" {
		out.Delivery, out.Reason, out.Note = m.Input.State, m.Input.Reason, m.Why
	}
	if m.State != a2aFailed || m.Input.State != "" {
		out.InputID = a2aDeliveryID(m.ID)
	}
	if old {
		out.Note = strings.TrimSpace("You sent the same text at " + m.Created.UTC().Format("15:04 UTC") +
			"; it was not sent again. " + out.Note)
	}
	return out, nil
}

// judgeSend puts text from c, about to be queued for session to, to the A2ASend rules: what to store. The same text
// sent again is the message stored first, which no rule judges again.
func (s *Domain) judgeSend(ctx context.Context, st Store, c Caller, to Ref, text string) (string, error) {
	if s.hooks == nil {
		return text, nil
	}
	if m, _, err := s.a2aFind(ctx, st, c, to, text, nil); m != nil || err != nil {
		return text, err
	}
	cause, err := s.a2aLineage(ctx, st, c)
	if err != nil {
		return "", err
	}
	return s.hooks.Send(ctx, c.Ref, causalContext(cause), hookwire.A2APayload{PeerKind: hookwire.PeerInternal,
		PeerID: to.Session, PeerMachineID: to.Machine, Text: text}, a2aValidText)
}

// a2aTitle is what to call session sess (at ref) to another Agent: its title, or its folder, or its id.
func a2aTitle(sess proto.Session, ref Ref) string {
	title := textfmt.AgentLabel(sess)
	if strings.Trim(title, "./") == "" { // no title and no folder to name it by
		return ref.Session
	}
	return title
}

// a2aDiscoverAll lists the internal sessions caller self can message (kind internal; offline: the offline ones too) and,
// unless the list is for one computer, the enabled external peers (kind external, session_id peer:<id>) with their
// capabilities, in a2aRank order.
func (s *Domain) a2aDiscoverAll(ctx context.Context, cfg assistantwire.A2AConfig, self Ref, machine string, offline bool) ([]any, error) {
	out := []any{}
	for _, p := range s.a2aDiscover(ctx, cfg, self, machine, offline) {
		out = append(out, p)
	}
	var err error
	if s.peers != nil && machine == "" {
		var external []any
		external, err = s.peers.PeerSessions(ctx)
		out = append(out, external...)
	}
	slices.SortStableFunc(out, func(x, y any) int { return cmp.Compare(a2aRank(x), a2aRank(y)) })
	return out, err
}

// a2aRank orders the list: Agents at work (working, blocked) first, then those free to take a message (idle, done and
// the external ones), then those whose computer does not say.
func a2aRank(entry any) int {
	p, internal := entry.(a2aSession)
	switch {
	case !internal || p.Status == proto.StatusIdle || p.Status == proto.StatusDone:
		return 1
	case p.Status == proto.StatusWorking || p.Status == proto.StatusBlocked:
		return 0
	}
	return 2
}

// a2aSession is an internal session as a2a_sessions lists it.
type a2aSession struct {
	Kind string `json:"kind"`
	Ref
	Title    string `json:"title"`
	Agent    string `json:"agent,omitempty"`
	Status   string `json:"status"`
	Launcher string `json:"launcher,omitempty"`
}

// a2aDiscover lists the sessions caller self can message, live or active in the last day, by computer and id, so that a
// list reads the same, and its next_cursor holds, in whatever order a computer reports them. offline: also those that do
// not run, which a message resumes. They are most sessions of a day and hardly ever anybody's peer again.
func (s *Domain) a2aDiscover(ctx context.Context, cfg assistantwire.A2AConfig, self Ref, machine string, offline bool) []a2aSession {
	out := []a2aSession{}
	owner := SessionCaller(self).Owner
	for _, d := range s.machines.List(ctx) {
		mid := d.ID
		if machine != "" && mid != machine {
			continue
		}
		for _, sess := range s.a2aSessionsOn(ctx, mid) {
			ref := Ref{mid, sess.SessionID}
			if ref != self && (offline || !a2aEnded(sess)) && s.discoverRecent(d, sess) && s.a2aReachable(ctx, ref, sess, owner) == nil && s.a2aAllowed(ctx, cfg, ref) {
				out = append(out, a2aSession{"internal", ref, a2aTitle(sess, ref), sess.Agent, sess.Status, sess.Launcher})
			}
		}
	}
	slices.SortFunc(out, func(x, y a2aSession) int {
		return cmp.Or(strings.Compare(x.Machine, y.Machine), strings.Compare(x.Session, y.Session))
	})
	return out
}

const discoveryHistoryWindow = 24 * time.Hour

func (s *Domain) discoverRecent(d assistantwire.Device, row proto.Session) bool {
	if d.Online || d.Reachable {
		switch {
		case row.Starting, row.BackgroundWorking, row.Status == proto.StatusWorking, row.Status == proto.StatusBlocked:
			return true
		case row.Status == proto.StatusIdle || row.Status == proto.StatusDone:
			if row.PaneID != "" || row.Attached {
				return true
			}
		}
	}
	return row.UpdatedAt.After(s.clock.Now().Add(-discoveryHistoryWindow))
}
