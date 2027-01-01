package codex

import (
	"context"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// A session's title says where it came from (title_source): one made of its first message ("prompt") is what the node
// gives a Codex thread's history too, and Persona's naming replaces it once it has a better one; the thread's own name
// (one the user gave it here or in another client of the thread) is never replaced. A thread starts with neither, so a
// row never stands in with its folder's name for one: the node would take that for the session's title.

// promptTitleLocked titles a session nobody named after its first message; false when it has a title already.
func (s *companionSession) promptTitleLocked(text string) bool {
	if s.row.Title != "" || s.row.IsSubagent {
		return false
	}
	title := harness.PromptTitle(text)
	if title == "" {
		return false
	}
	s.row.Title, s.row.TitleSource = title, proto.TitleSourcePrompt
	return true
}

// nameLocked takes the thread's name (thread/name/updated, or the thread a start reads) as the session's title: the
// user's when it is the one the session already has from them, of no known provenance otherwise.
func (s *companionSession) nameLocked(name string) bool {
	if name == "" || name == s.row.Title {
		return false
	}
	s.row.Title, s.row.TitleSource, s.row.TitleManual = name, proto.TitleSourceUnknown, false
	return true
}

// rename names the session's thread (thread/name/set), where every client of the thread reads it, running or not, and
// keeps the name as the user's title.
func (r *Runtime) rename(ctx context.Context, s *companionSession, title string) (any, error) {
	title = strings.Join(strings.Fields(title), " ")
	if title == "" {
		return nil, &rpc.Error{Code: "invalid_title"}
	}
	r.mu.Lock()
	thread := s.row.SourceThreadID
	r.mu.Unlock()
	if err := r.withThread(ctx, s, func(app *companion) error {
		return app.wire.Call(ctx, "thread/name/set", map[string]string{"threadId": thread, "name": title}, nil)
	}); err != nil {
		return nil, err
	}
	r.mu.Lock()
	s.row.Title, s.row.TitleSource, s.row.TitleManual = title, proto.TitleSourceManual, true
	r.keepLocked()
	r.publishLocked()
	r.unlockAndSend()
	return nil, nil
}
