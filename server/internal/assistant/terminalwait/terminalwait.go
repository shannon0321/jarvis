// Package terminalwait lists the interactive terminals Agents opened with `personad tty-exec`, on every computer, so
// the main conversation can offer the owner the terminal the command waits in.
//
// The node marks a session that runs such a command with its `interactive_terminal` facet. A list row of the paged
// Agents list carries no facets, and the main conversation shows no other session, so without this list the owner has
// no way to see that a command waits for their password or code. This package only reads what the node reported. The
// owner types into the terminal itself, over the hub's terminal stream; nothing here carries input.
//
// It takes the session lists the assistant is handed, keeps each computer's terminals, and on every change sends the
// whole list as one event. GET /api/v1/interactive-terminals answers the same list for a page that just loaded.
package terminalwait

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/deeplink"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Terminal is one interactive command and the terminal it waits in.
type Terminal struct {
	// ID is the command's run (the facet's id): another command in the same session is another terminal.
	ID           string `json:"id"`
	MachineID    string `json:"machine_id"`
	MachineName  string `json:"machine_name,omitempty"`
	SessionID    string `json:"session_id"`
	SessionTitle string `json:"session_title,omitempty"`
	TodoID       string `json:"todo_id,omitempty"`
	TodoTitle    string `json:"todo_title,omitempty"`
	// Title and Hint are the command's own words (`--title`, `--hint`), or the prompt the node read on its screen.
	Title string `json:"title,omitempty"`
	Hint  string `json:"hint,omitempty"`
	// Waiting: the node reads a prompt on the terminal now (a password, a code, a confirmation).
	Waiting   bool      `json:"waiting"`
	StartedAt time.Time `json:"started_at,omitzero"`
	// TerminalURL is the web app's path of the session's terminal view (AGENTS/protocol/deep-links.md).
	TerminalURL string `json:"terminal_url"`
}

// Dependencies are what the assistant lends the package.
type Dependencies struct {
	// MachineName is a computer's name; its id when it has none.
	MachineName func(machine string) string
	// TodoOf is the open to-do the session works for, if any.
	TodoOf func(ctx context.Context, machine, session string) (id, title string)
	// Event tells the apps.
	Event func(ctx context.Context, ev map[string]any)
	// Handle adds one of the routes the hub relays; New adds the list's route with it.
	Handle func(pattern string, fn http.HandlerFunc)
	// Full says whether the request came from a device that may do everything.
	Full func(r *http.Request) bool
}

type Domain struct {
	deps      Dependencies
	mu        sync.Mutex
	byMachine map[string][]Terminal
}

func New(deps Dependencies) *Domain {
	if deps.MachineName == nil {
		deps.MachineName = func(machine string) string { return machine }
	}
	if deps.TodoOf == nil {
		deps.TodoOf = func(context.Context, string, string) (string, string) { return "", "" }
	}
	d := &Domain{deps: deps, byMachine: map[string][]Terminal{}}
	if deps.Handle != nil {
		d.register()
	}
	return d
}

// register adds GET /api/v1/interactive-terminals.
func (d *Domain) register() {
	d.deps.Handle("GET /api/v1/interactive-terminals", func(w http.ResponseWriter, r *http.Request) {
		if d.deps.Full != nil && !d.deps.Full(r) {
			apierr.WriteCode(w, http.StatusForbidden, "forbidden", i18n.Err("assistant-terminal-wait.full_only"))
			return
		}
		apierr.WriteJSON(w, map[string]any{"terminals": d.List()})
	})
}

// Listed takes a computer's whole session list. It sends the event when the computer's terminals changed.
func (d *Domain) Listed(ctx context.Context, machine string, rows []proto.Session) {
	if d == nil { // a Service a test builds without New
		return
	}
	var found []Terminal
	for _, row := range rows {
		facet := terminalOf(row)
		if facet == nil {
			continue
		}
		todoID, todoTitle := d.deps.TodoOf(ctx, machine, row.SessionID)
		found = append(found, Terminal{
			ID: facet.ID, MachineID: machine, MachineName: cmp.Or(d.deps.MachineName(machine), machine),
			SessionID: row.SessionID, SessionTitle: row.Title, TodoID: todoID, TodoTitle: todoTitle,
			Title: cmp.Or(facet.Title, facet.Command), Hint: facet.PromptHint,
			Waiting: row.Status == proto.StatusBlocked, StartedAt: facet.StartedAt,
			TerminalURL: deeplink.Session(machine, row.SessionID) + "?view=term",
		})
	}
	sortTerminals(found)
	d.mu.Lock()
	if slices.Equal(d.byMachine[machine], found) {
		d.mu.Unlock()
		return
	}
	if len(found) == 0 {
		delete(d.byMachine, machine)
	} else {
		d.byMachine[machine] = found
	}
	all := d.listLocked()
	d.mu.Unlock()
	if d.deps.Event != nil {
		d.deps.Event(ctx, map[string]any{"type": assistantwire.InteractiveTerminalsEvent, "terminals": all})
	}
}

// List is every computer's terminals, the oldest command first.
func (d *Domain) List() []Terminal {
	if d == nil {
		return []Terminal{}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.listLocked()
}

func (d *Domain) listLocked() []Terminal {
	all := []Terminal{}
	for _, list := range d.byMachine {
		all = append(all, list...)
	}
	sortTerminals(all)
	return all
}

// terminalOf is the running interactive command of a session that still runs; nil for any other, and for a row whose
// computer is disconnected (unknown: the devices keep its last list while the node is away) or gone (offline).
func terminalOf(row proto.Session) *proto.InteractiveTerminal {
	if row.Facets == nil || row.Facets.InteractiveTerminal == nil || row.Facets.InteractiveTerminal.ID == "" ||
		row.Archived || row.Status == proto.StatusOffline || row.Status == proto.StatusUnknown {
		return nil
	}
	return row.Facets.InteractiveTerminal
}

// Detached: the computer's node left. Its commands cannot be reached now (a node that comes back lists its sessions
// again, and a command still running comes back with them).
func (d *Domain) Detached(ctx context.Context, machine string) { d.Listed(ctx, machine, nil) }

// Supervision is what a supervision message says of the terminals of a to-do's Agents, or of the session the signal
// is about: what the command is, what it waits for, where, and the link to its terminal. Never anything typed: the
// hint is the command's own `--hint` or the node's fixed reading of its prompt ("Password:", "Verification code:").
// web is the hub's public address; without one the link is the web app's path.
func (d *Domain) Supervision(web, todoID, machine, session string) []prompts.SuperviseTerminal {
	var out []prompts.SuperviseTerminal
	for _, x := range d.List() {
		if (todoID == "" || x.TodoID != todoID) && (session == "" || x.MachineID != machine || x.SessionID != session) {
			continue
		}
		out = append(out, prompts.SuperviseTerminal{Title: x.Title, Hint: x.Hint, Machine: x.MachineName, Session: x.SessionID,
			Waiting: x.Waiting, URL: cmp.Or(deeplink.Web(web, x.TerminalURL), x.TerminalURL)})
	}
	return out
}

func sortTerminals(list []Terminal) {
	slices.SortFunc(list, func(a, b Terminal) int {
		return cmp.Or(a.StartedAt.Compare(b.StartedAt), cmp.Compare(a.MachineID, b.MachineID),
			cmp.Compare(a.SessionID, b.SessionID), cmp.Compare(a.ID, b.ID))
	})
}

// Announcer is the part of the devices that says what a computer's node can do.
type Announcer interface {
	NodeAnnounced(machine, capability string) bool
}

// BindKeys binds an answer to a screen card of interactive terminal run terminalID to that run (session.keys params):
// typing goes to that run only, and Terminate is a control of its own. An answer to any other screen card is left as
// it is. A node that cannot take it is told to update rather than given keys it would press in any pane.
func BindKeys(params map[string]any, machine, terminalID, action string, devices any) error {
	if terminalID == "" {
		return nil
	}
	capability := nodeproto.InteractiveTerminalKeys
	if action == proto.TerminateInteractiveTerminal {
		capability = nodeproto.InteractiveTerminalControl
	}
	if nodes, ok := devices.(Announcer); !ok || !nodes.NodeAnnounced(machine, capability) {
		return &rpc.Error{Code: "node_outdated", Message: i18n.T(i18n.Default, "node-tty.update_required")}
	}
	params["interactive_terminal_id"], params["action"] = terminalID, action
	return nil
}
