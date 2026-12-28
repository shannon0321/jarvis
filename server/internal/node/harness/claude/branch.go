package claude

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

func (c *connection) branch(ctx context.Context, s *session, p params, rewind bool) (any, error) {
	s.mu.Lock()
	if s.turn != "" || len(s.order) > 0 || len(s.row.Background) > 0 {
		s.mu.Unlock()
		if rewind {
			return nil, refuse("conversation_busy")
		}
		return nil, refuse("fork_turn_running")
	}
	if s.row.Archived {
		s.mu.Unlock()
		return nil, refuse("conversation_archived")
	}
	if s.stored && c.cfg.Transcript != nil {
		if err := s.restoreTranscript(c.transcriptPath(s)); err != nil {
			s.mu.Unlock()
			return nil, err
		}
	}
	items := s.items[""]
	if !rewind && !s.native && !s.launch.Fork {
		s.mu.Unlock()
		return nil, refuse("fork_unsupported")
	}
	end, err := branchPoint(items, p, rewind)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	l := s.launch
	if s.native && !l.Fork {
		l.ResumeID, l.ResumeAt = s.transcript(), ""
	}
	l.NativeID, l.Fork = uuid(), l.ResumeID != ""
	if !rewind {
		l.ID = l.NativeID
	}
	// A boundary is a Claude message UUID, not the SDK's per-result or system event id.
	cut := rewind || p.At != ""
	if cut {
		l.ResumeID = cmp.Or(l.ResumeID, s.transcript())
		l.ResumeAt, l.Fork = "", true
		for i := end - 1; i >= 0; i-- {
			it := items[i]
			if id := s.nativeIDs[it.ID]; (it.Role == "assistant" || it.Role == "user") && validUUID(id) {
				l.ResumeAt = id
				break
			}
		}
		if l.ResumeAt == "" {
			// The retained prefix contains only startup diagnostics. The next input can start an empty native session.
			if slices.ContainsFunc(items[:end], func(it proto.Item) bool { return it.Role != "system" }) {
				s.mu.Unlock()
				if rewind {
					return nil, refuse("rewind_mismatch")
				}
				return nil, refuse("fork_mismatch")
			}
			l.ResumeID, l.Fork = "", false
		}
	}
	branch := c.newSession(l)
	branch.items[""] = slices.Clone(items[:end])
	for _, it := range branch.items[""] {
		branch.nativeIDs[it.ID] = s.nativeIDs[it.ID]
	}
	branch.row.Rev = int64(end)
	for _, it := range branch.items[""] {
		if it.Kind == proto.KindText {
			branch.row.LastText = shortText(it.Text)
		}
	}
	branch.row.WorkspaceID, branch.overviewControl = s.row.WorkspaceID, s.overviewControl
	branch.row.Title, branch.row.TitleSource, branch.row.TitleManual = s.row.Title, s.row.TitleSource, s.row.TitleManual
	s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	w, err := c.launch(c.ctx, l, true)
	if err != nil {
		return nil, err
	}
	if rewind {
		s.mu.Lock()
		// No input can race this edit. Nevertheless a background wake may have begun on stdout while spawning.
		if s.turn != "" || len(s.row.Background) > 0 {
			s.mu.Unlock()
			w.stop()
			go c.follow(nil, w)
			return nil, refuse("conversation_busy")
		}
		old := s.worker
		s.worker, s.launch, s.native, s.history, s.activePermission = w, l, false, branch.history, ""
		s.pending = nil
		s.startReading()
		c.askContext(s, w)
		s.items, s.nativeIDs = branch.items, branch.nativeIDs
		s.sent = make(map[string]*input)
		s.row.Background, s.row.Subagents = nil, nil
		s.row.SetBackgroundEnded(nil)
		s.row.UpdatedAt = c.cfg.Clock.Now()
		s.row.LastText = ""
		for i := end - 1; i >= 0; i-- {
			if it := s.items[""][i]; it.Kind == proto.KindText {
				s.row.LastText = shortText(it.Text)
				break
			}
		}
		s.row.Rev++
		if s.watches[""] {
			c.replay(s, "", 0, end, true)
		}
		rec := s.record() // it goes on in another Claude session now: a resume after a restart takes that one
		s.mu.Unlock()
		c.keepLogged(rec)
		if old != nil {
			old.stop()
		}
		go c.follow(s, w)
		c.publish()
		return map[string]any{"prompt": p.Prompt, "restore": "conversation", "code_restored": false, "input_cleared": false}, nil
	}
	branch.worker = w
	branch.startReading()
	c.askContext(branch, w)
	if err := c.keepSession(branch); err != nil { // before anything lists it, as a start
		w.stop()
		go c.follow(nil, w)
		return nil, err
	}
	c.mu.Lock()
	c.sessions[l.ID] = branch
	c.mu.Unlock()
	c.publish()
	go c.follow(branch, w)
	branch.mu.Lock()
	row := branch.snapshot()
	branch.mu.Unlock()
	return map[string]any{"session_id": l.ID, "session": row}, nil
}

func branchPoint(items []proto.Item, p params, rewind bool) (int, error) {
	if !rewind {
		if p.At == "" {
			return len(items), nil
		}
		i := slices.IndexFunc(items, func(it proto.Item) bool { return it.ID == p.At && it.Role == "assistant" && it.Kind == proto.KindText })
		if i < 0 {
			return 0, refuse("fork_mismatch")
		}
		for i++; i < len(items) && !transcript.IsVisibleExchange(items[i]); i++ {
		}
		return i, nil
	}
	if p.Restore != "" && p.Restore != "conversation" {
		return 0, refuse("rewind_code_unsupported")
	}
	occurrence, after := 0, 0
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it.Role != "user" || it.Kind != proto.KindText || it.Facets.Input == nil {
			continue
		}
		if strings.TrimSpace(it.Text) == strings.TrimSpace(p.Prompt) {
			occurrence++
			if occurrence == max(p.Occurrence, 1) && (p.PromptsAfter == nil || after == *p.PromptsAfter) {
				return i, nil
			}
		}
		after++
	}
	return 0, refuse("rewind_mismatch")
}
