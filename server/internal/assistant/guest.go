package assistant

import (
	"context"
	"errors"
	"fmt"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// Guest conversations (docs/assistant/assistant.md ("Guest conversations"), #5195): a conversation an extension opens to answer someone else
// for the user (the Feishu extension's auto replies) with POST /api/v1/assistant/conversations guest.tools. It runs in
// its own directory (guestDir: no CLAUDE.md, memory or skills of the assistant's), on the node with no built-in tools
// and only Persona's MCP server (node/assistant_guest.go), and here it is listed and may call only the connector tools
// it was given: none of the assistant's own (agents, mail, the knowledge base, conversations…), the phone's, Cua's or
// ego's. The assistant keeps which conversations are guests and what tools they may call in its
// store (assistant.guests); a node's call it cannot tell about (the store unreadable) is refused.

const guestsKey = "assistant.guests"

// guestDir is where guest conversations run, next to the assistant's directory, spelled as assistantRel is.
var guestDir = compat.StateDir + "/guest"

// maxGuestTools bounds guest.tools.
const maxGuestTools = 8

// guestKeep is how long a guest conversation is remembered after it started (a conversation that old is not resumed
// by anything that opens guests: the Feishu extension keeps its runs three days).
const guestKeep = 30 * 24 * time.Hour

// GuestSpec is a guest conversation's guest: the connector tools it may use.
type GuestSpec struct {
	Tools []string `json:"tools"`
}

type guestConv struct {
	MachineID string    `json:"machine_id"`
	Tools     []string  `json:"tools"`
	At        time.Time `json:"at"`
}

type guestBook struct {
	mu     sync.Mutex
	loaded bool
	m      map[string]*guestConv // by session id
}

var errGuestsUnreadable = errors.New("guest conversations unreadable")

// guestsLocked reads the book once; s.guests.mu is held.
func (s *Service) guestsLocked(ctx context.Context) error {
	b := &s.guests
	if b.loaded {
		return nil
	}
	m := map[string]*guestConv{}
	if st := s.store(); st != nil {
		if _, err := st.Setting(ctx, guestsKey, &m); err != nil {
			return fmt.Errorf("%w: %v", errGuestsUnreadable, err)
		}
	}
	if m == nil {
		m = map[string]*guestConv{}
	}
	b.m, b.loaded = m, true
	return nil
}

// newGuestSessionID is the id the manager registers before asking the node to start. Claude Code lists the
// conversation's tools while it starts, which can be before assistant.send answers, so a node-generated id would leave
// its first list empty.
func newGuestSessionID() string {
	id := randomHex(16)
	return fmt.Sprintf("%s-%s-%s-%s-%s", id[:8], id[8:12], id[12:16], id[16:20], id[20:])
}

// guestSet notes that a conversation the hub is about to start is a guest with tools.
func (s *Service) guestSet(ctx context.Context, machine, id string, tools []string) error {
	return s.guestPut(ctx, id, &guestConv{MachineID: machine, Tools: slices.Clone(tools)})
}

// guestDrop forgets guest id.
func (s *Service) guestDrop(ctx context.Context, id string) error {
	b := &s.guests
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := s.guestsLocked(ctx); err != nil {
		return err
	}
	if b.m[id] == nil {
		return nil
	}
	delete(b.m, id)
	return s.saveGuestsLocked(ctx)
}

func (s *Service) guestPut(ctx context.Context, id string, g *guestConv) error {
	b := &s.guests
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := s.guestsLocked(ctx); err != nil {
		return err
	}
	now := time.Now().UTC()
	for k, g := range b.m {
		if now.Sub(g.At) > guestKeep {
			delete(b.m, k)
		}
	}
	g.At = now
	b.m[id] = g
	return s.saveGuestsLocked(ctx)
}

// saveGuestsLocked writes the book; s.guests.mu is held.
func (s *Service) saveGuestsLocked(ctx context.Context) error {
	b := &s.guests
	st := s.store()
	if st == nil {
		return nil
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return st.PutSetting(sctx, guestsKey, b.m)
}

// guestOf says whether machine's conversation session is a guest, and its tools; an error when that cannot be told.
func (s *Service) guestOf(ctx context.Context, machine, session string) ([]string, bool, error) {
	if session == "" {
		return nil, false, nil
	}
	b := &s.guests
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := s.guestsLocked(ctx); err != nil {
		return nil, false, err
	}
	g := b.m[session]
	if g == nil || g.MachineID != machine {
		return nil, false, nil
	}
	return slices.Clone(g.Tools), true, nil
}

// isGuest is guestOf's answer for notices and model picks. If the store is unreadable, treat the
// conversation as ordinary here. Tool authorization handles store errors separately.
func (s *Service) isGuest(ctx context.Context, machine, session string) bool {
	_, guest, err := s.guestOf(ctx, machine, session)
	if err != nil {
		s.logf("assistant: %v", err)
	}
	return guest
}

// checkGuest validates guest.tools: one to maxGuestTools names, each a connector's tool (an extension's), none of the
// assistant's own, the phone's, Cua's or ego's.
func (s *Service) checkGuest(ctx context.Context, g *GuestSpec) error {
	if g == nil {
		return nil
	}
	if len(g.Tools) == 0 || len(g.Tools) > maxGuestTools {
		return fmt.Errorf("guest.tools: 1 to %d connector tools", maxGuestTools)
	}
	seen := map[string]bool{}
	for i, name := range g.Tools {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			return fmt.Errorf("guest.tools[%d]: empty or repeated", i)
		}
		seen[name] = true
		if s.ext == nil || !s.ext.ConnectorTool(name) || s.isOwnTool(ctx, name) {
			return fmt.Errorf("guest.tools[%d]: %q is not a connector's tool", i, name)
		}
		g.Tools[i] = name
	}
	return nil
}

// guestPrepare makes a guest conversation's directory on machine and says where it is. A node that does not know
// guest conversations refuses: nothing starts there.
func (s *Service) guestPrepare(ctx context.Context, machine string) (string, error) {
	hello := s.hello(ctx)
	md := prompts.RenderAssistantGuestRules(prompts.AssistantGuestRules{Owner: strings.TrimSpace(hello.Owner), Language: answerLanguage(hello.Locale)})
	var prep struct {
		Cwd string `json:"cwd"`
	}
	// rules_md, and the same text as the legacy claude_md for a node from before it.
	params := map[string]any{"dir": guestDir, "rules_md": md, "claude_md": md}
	if err := s.call(ctx, machine, DeviceAssistantGuestPrepare, params, &prep); err != nil {
		if strings.Contains(err.Error(), "unknown method") {
			return "", badRequest(i18n.Err("assistant-start.guest_node_too_old"), s.lang(ctx))
		}
		return "", err
	}
	if prep.Cwd == "" {
		return "", errors.New("the node prepared no guest directory")
	}
	return prep.Cwd, nil
}
