package extmgr

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/extwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// What the code moved here from the hub still asks of the hub's own parts — its interaction queue, its pushes, its
// model configuration and launchers — over the bus (app.call on extwire.AppHub).

// adminNow is the admin UI's clock (tests move it).
func (h *Manager) adminNow() time.Time {
	if h.admin.now != nil {
		return h.admin.now()
	}
	return time.Now()
}

// The send_messages states (the hub's send.go): a send claimed, done, or cut off without knowing.
const (
	sendDelivered = "delivered"
	sendUnknown   = "unknown"
	sendSending   = "sending"
)

// screenPort is macOS's Screen Sharing (VNC).
const screenPort = 5900

// portAllowed: the port of m the app may open that is this code's to say: the screen of a Mac the plugin cua or ego
// is on for.
func (h *Manager) portAllowed(m *Machine, port int) bool {
	if port != screenPort {
		return false
	}
	if c := h.computerOf(m); c != nil && c.Enabled {
		return true
	}
	if b := h.browserOf(m); b != nil && b.Enabled {
		return true
	}
	return false
}

// pushLocalized sends every device a push in its language (build is called once per language).
func (h *Manager) pushLocalized(build func(i18n.Lang) map[string]any, collapseID string) {
	payloads := map[string]map[string]any{}
	for _, l := range i18n.Langs {
		payloads[string(l)] = build(l)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := h.callHub(ctx, extwire.HubPushLocalized, map[string]any{"payloads": payloads, "collapse_id": collapseID}, nil); err != nil {
		h.logf("push: %v", err)
	}
}

// asker is the conversation a card the manager has the hub make belongs to: the clients put a card into the chat of
// its machine and session, so one with no session shows only in "Needs you".
type asker struct{ machine, session string }

// assistantAsker is the assistant conversation sessionID (on the assistant's machine); with none, a card of machine.
func (h *Manager) assistantAsker(sessionID, machine string) asker {
	if h.opts.AssistantMachine != nil {
		if mid := h.opts.AssistantMachine(); sessionID != "" && mid != "" {
			return asker{mid, sessionID}
		}
	}
	return asker{machine, ""}
}

// assistantToolsNow are the assistant's tools as it last listed them (none before it connects): a connector's tool
// may not shadow one (builtinTools).
func (h *Manager) assistantToolsNow() []proto.Tool {
	if h.opts.AssistantTools == nil {
		return nil
	}
	return h.opts.AssistantTools()
}

// inSpace: an assistant conversation working in cwd is in a space (any space: this side does not read the manager's
// registry, and asking more is the safe answer). What it says leaves the space only with
// the user knowing: its writes are confirmed on the phone each time, whatever the gate rules
// allow. A directory inside the space counts too (identity.InSpace, #2368): this can only ask more.
func inSpace(cwd string) bool { return cwd != "" && identity.InSpace(cwd) }

// askerCwd is the directory of the conversation by is ("" when it names none or its machine does not list it).
func (h *Manager) askerCwd(by asker) string {
	if by.session == "" {
		return ""
	}
	cwd := ""
	if m := h.machineByID(by.machine); m != nil {
		h.findSession(m, func(s *proto.Session) bool {
			if s.SessionID != by.session {
				return false
			}
			cwd = s.Cwd
			return true
		})
	}
	return cwd
}
