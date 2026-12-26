package assistant

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A cursor is process-local: rebuilding it after a manager restart invalidates old
// watches. Slot 0 serves agent/supervisor watches; slot 1 serves assistant watches so
// supervisor link updates never wake running assistant sessions.
type mcpToolChanges struct {
	mu      sync.Mutex
	cursor  [2]string
	changed [2]chan struct{}
}

func (c *mcpToolChanges) snapshot() (string, <-chan struct{}) { return c.snapshotFor(false) }

func (c *mcpToolChanges) snapshotFor(assistant bool) (string, <-chan struct{}) {
	i := 0
	if assistant {
		i = 1
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.changed[i] == nil {
		c.cursor[i], c.changed[i] = randomHex(16), make(chan struct{})
	}
	return c.cursor[i], c.changed[i]
}

func (c *mcpToolChanges) notify()        { c.wake(0, 1) }
func (c *mcpToolChanges) notifyLeaders() { c.wake(0) }

func (c *mcpToolChanges) wake(slots ...int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, i := range slots {
		if c.changed[i] != nil {
			close(c.changed[i])
		}
		c.cursor[i], c.changed[i] = randomHex(16), make(chan struct{})
	}
}

// mcpToolsHeartbeat bounds a revision-aware discovery subscription.
var mcpToolsHeartbeat = 30 * time.Second

// mcpToolsWatchEvent is a test-only observation hook. Production leaves it nil.
var mcpToolsWatchEvent func(string)

func noteMCPWatchEvent(event string) {
	if mcpToolsWatchEvent != nil {
		mcpToolsWatchEvent(event)
	}
}

func (s *Service) sessionMCPToolsSince(ctx context.Context, machine, session string, assistant, guest bool, since string) map[string]any {
	ctx = context.WithValue(ctx, guardDecisionKey{}, &guardDecisionCapture{})
	asstWatch := assistant && !s.isLeaderSession(machine, session)
	base, changed := s.mcpChanges.snapshotFor(asstWatch)
	cursor := s.toolsCursor(ctx, machine, session, assistant, base)
	if since == cursor {
		noteMCPWatchEvent("wait")
		timer := time.NewTimer(mcpToolsHeartbeat)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return map[string]any{"revision": cursor, "unchanged": true}
		case <-timer.C:
			noteMCPWatchEvent("heartbeat")
			// A heartbeat also rechecks filter state: expiry and read recovery do not call notify themselves.
			base, _ = s.mcpChanges.snapshotFor(asstWatch)
			ctx = context.WithValue(ctx, guardDecisionKey{}, &guardDecisionCapture{})
			if next := s.toolsCursor(ctx, machine, session, assistant, base); next == cursor {
				return map[string]any{"revision": cursor, "unchanged": true}
			}
		case <-changed:
			base, _ = s.mcpChanges.snapshotFor(asstWatch)
		}
	}
	// Filter with a fresh capture and return its decision as the revision too. An admission read and a list read may
	// disagree transiently, but the list and revision a client caches always come from the same effective decision.
	capture := &guardDecisionCapture{}
	ctx = context.WithValue(ctx, guardDecisionKey{}, capture)
	tools, verifiedAssistant, err := s.sessionMCPToolsChecked(ctx, machine, session, assistant, guest)
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	if tools == nil {
		tools = []proto.Tool{}
	}
	list := map[string]any{"tools": tools,
		"assistant": verifiedAssistant, "revision": s.toolsCursor(ctx, machine, session, assistant, base)}
	if len(capture.disabled) > 0 {
		list["disabled"] = capture.disabled
	}
	return list
}

// extensionToolsChanged is extmgr's word that the extensions' tools may have changed (extmgr Options.ToolsChanged: an
// extension configured, switched, installed, upgraded, removed or started again). Every tool watch lists again, and a
// conversation whose tools did change is sent tools/list_changed, so turning ego on for a Mac brings browser_look and
// browser_run to a running conversation at once.
func (s *Service) ExtensionToolsChanged() { s.mcpChanges.notify() }

// extensionToolsWait bounds the extensions' answer for a revision: a manager whose extensions are still starting does
// not hold a tool watch up.
const extensionToolsWait = 2 * time.Second

// extensionToolsDigest is a digest of the tools the extensions offer this kind of conversation now (Cua's, ego's, the
// connectors'), their order aside. The tool-list revision carries it (toolsCursor), so a change there that nothing
// announced still reaches a running conversation at its watch's next heartbeat. "" without extensions, or when they
// do not answer within extensionToolsWait.
func (s *Service) extensionToolsDigest(ctx context.Context, assistant bool) string {
	if s.ext == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, extensionToolsWait)
	defer cancel()
	agents, assistantOnly := s.ext.AgentTools(ctx, assistant)
	if len(agents)+len(assistantOnly) == 0 {
		return ""
	}
	items := make([]string, 0, len(agents)+len(assistantOnly))
	for _, t := range slices.Concat(agents, assistantOnly) {
		items = append(items, t.Name+"\x00"+t.Description+"\x00"+string(t.InputSchema))
	}
	slices.Sort(items)
	h := sha256.New()
	for _, item := range items {
		h.Write([]byte(item))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// toolsCursor is the revision of machine's conversation session's tool list: the guard's (guardDiscoveryCursor, on
// base), the extensions' tools (extensionToolsDigest) and the owner's tool policy's revision.
func (s *Service) toolsCursor(ctx context.Context, machine, session string, assistant bool, base string) string {
	cursor := s.guardDiscoveryCursor(ctx, machine, session, assistant, base)
	if s.knowledge.Mounted() {
		cursor += ":knowledge"
	}
	if digest := s.extensionToolsDigest(ctx, assistant); digest != "" {
		cursor += ":ext=" + digest
	}
	if _, revision, _ := s.ownerPolicy(ctx); revision > 0 {
		cursor += ":policy=" + strconv.FormatInt(revision, 10)
	}
	return cursor
}
