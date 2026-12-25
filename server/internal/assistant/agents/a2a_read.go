package agents

// a2a_read (#13831): a session in A2A scope reads another session's recent conversation, for example one the user
// quoted with @ (node/session_mention.go tells the Agent its address). It reaches the sessions a2a_send reaches, never
// the assistant's own conversations, and reads them as agent_read does.

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/shannon0321/jarvis/server/internal/readview"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

const (
	a2aReadTurns    = 2  // turns a read without turns returns
	a2aReadMaxTurns = 10 // the most one read returns
)

// errA2ANoSession: the read names no session it may read (a2aReadable).
const errA2ANoSession a2aError = "A2A session not found: use the exact machine_id and session_id from a2a_sessions or a quoted session"

// a2aRead is the recent conversation of session to for caller from: its messages, replies and one line per tool call,
// cut as transcriptText cuts. The target is one a2a_send may address in this scope (a2aAllowed: never a guest, work,
// pending, hidden, archived or space session), listed on its computer and not the assistant's (a2aReadable). Reading
// does not need the target to take messages, so a read-only session in scope can be read too.
func (s *Domain) a2aRead(ctx context.Context, cfg assistantwire.A2AConfig, from, to Ref, turns int, w readview.Window) (string, error) {
	if !a2aValidID(to.Machine) || !a2aValidID(to.Session) || to == from {
		return "", errA2AInvalid
	}
	if !s.a2aAllowed(ctx, cfg, to) {
		return "", errA2AUnavailable
	}
	sess, ok := s.a2aReadable(ctx, to)
	if !ok {
		return "", s.missing(to.Machine, errA2ANoSession)
	}
	if turns <= 0 {
		turns = a2aReadTurns
	}
	var res struct {
		Items []proto.Item `json:"items"`
	}
	if err := s.nodes.Call(ctx, to.Machine, assistantwire.DeviceSessionItems, map[string]any{"session_id": to.Session, "turns": min(turns, a2aReadMaxTurns)}, &res); err != nil {
		return "", err
	}
	machine := to.Machine
	if d, ok := s.machines.Lookup(ctx, to.Machine); ok && d.Name != "" {
		machine = d.Name
	}
	title := textfmt.AgentLabel(sess)
	if strings.Trim(title, "./") == "" { // no title and no folder to name it by
		title = to.Session
	}
	state := textfmt.FirstNonEmpty(sess.Status, proto.StatusUnknown)
	if w.Active() {
		scope := s.views.Bind(ctx, from.Machine+"\x00"+from.Session, "a2a_read", cfg, to, turns)
		blocks, _ := textfmt.TranscriptBlocks(res.Items, nil, 0)
		return w.Project(state+"\n"+strings.Join(blocks, ""), scope, s.clock.Now())
	}
	if sess.Cwd != "" {
		state += ", " + sess.Cwd
	}
	// Tool-result text, as agent_read's head: which session, who answers there, where, in what state.
	head := fmt.Sprintf("%s · %s on %s (%s)", title, textfmt.FirstNonEmpty(sess.AgentLabel, sess.Agent, "claude"), machine, state)
	return textfmt.Transcript(head, res.Items, nil, textfmt.PreviewMessageRunes), nil
}

// a2aReadable is session ref as its computer lists it, when an A2A read may return it: visible (a2aVisible) and an
// Agent's, not one of the assistant's conversations, whose chats are the owner's and read with agent_read conversation.
func (s *Domain) a2aReadable(ctx context.Context, ref Ref) (proto.Session, bool) {
	for _, sess := range s.a2aSessionsOn(ctx, ref.Machine) {
		if sess.SessionID == ref.Session {
			return sess, s.a2aVisible(sess) && !sess.Assistant
		}
	}
	return proto.Session{}, false
}

func (s *Domain) page(w readview.Window, scope readview.Scope, data any, err error) (string, error) {
	if err != nil {
		return "", err
	}
	if text, ok := data.(string); ok {
		return w.Project(text, scope, s.clock.Now())
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	return w.Project(string(raw), scope, s.clock.Now())
}
