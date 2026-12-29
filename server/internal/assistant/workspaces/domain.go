// Package workspaces owns manager-side workspace discovery and durable snapshot caching (GET /api/v1/workspaces).
package workspaces

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"path"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// MaxPathBytes is the longest directory path discovery accepts.
const MaxPathBytes = 8192

// ErrPath reports an invalid workspace path.
var ErrPath = errors.New("invalid workspace path")

// SnapshotStore keeps per-machine workspace snapshots; snapshots never fall back to memory.
type SnapshotStore interface {
	ListWorkspaceSnapshots(context.Context) ([]managerstore.WorkspaceSnapshotRow, error)
	SaveWorkspaceSnapshot(context.Context, string, json.RawMessage) error
}

// Machine is a computer as discovery sees it: its routable ID and online status.
type Machine struct {
	ID     string
	Online bool
}

// Dependencies configures a workspaces Domain.
type Dependencies struct {
	Store         func() SnapshotStore
	Machines      func() []Machine
	HasMachine    func(string) bool
	Canonical     func(string) string
	NodeCall      func(ctx context.Context, machine, method string, params, out any) error
	SessionsWhere func(machine string, keep func(*proto.Session) bool) ([]proto.Session, int)
	RequestLang   func(*http.Request) i18n.Lang
	Clock         func() time.Time
}

// Domain serializes workspace discovery so a slow earlier request cannot overwrite a later snapshot.
type Domain struct {
	deps       Dependencies
	discoverMu sync.Mutex
}

// New constructs a workspaces Domain.
func New(deps Dependencies) *Domain {
	if deps.Store == nil {
		deps.Store = func() SnapshotStore { return nil }
	}
	if deps.Machines == nil {
		deps.Machines = func() []Machine { return nil }
	}
	if deps.HasMachine == nil {
		deps.HasMachine = func(string) bool { return false }
	}
	if deps.Canonical == nil {
		deps.Canonical = func(id string) string { return id }
	}
	if deps.NodeCall == nil {
		deps.NodeCall = func(context.Context, string, string, any, any) error {
			return errors.New("workspaces: node call unavailable")
		}
	}
	if deps.SessionsWhere == nil {
		deps.SessionsWhere = func(string, func(*proto.Session) bool) ([]proto.Session, int) { return nil, 0 }
	}
	if deps.RequestLang == nil {
		deps.RequestLang = func(*http.Request) i18n.Lang { return i18n.En }
	}
	if deps.Clock == nil {
		deps.Clock = time.Now
	}
	return &Domain{deps: deps}
}

// RegisterRoutes binds the workspace discovery endpoint on handle.
func (d *Domain) RegisterRoutes(handle func(string, http.HandlerFunc)) {
	handle("GET /api/v1/workspaces", d.HandleGet)
}

func (d *Domain) machineOf(id string) (Machine, bool) {
	if id == "" || !d.deps.HasMachine(id) {
		return Machine{}, false
	}
	canon := d.deps.Canonical(id)
	for _, m := range d.deps.Machines() {
		if m.ID == canon {
			return m, true
		}
	}
	return Machine{}, false
}

func (d *Domain) machineOnline(id string) bool {
	m, ok := d.machineOf(id)
	return ok && m.Online
}

// EffectiveMachine resolves an absorbed machine alias to its current routable ID.
func (d *Domain) EffectiveMachine(id string) string {
	if m, ok := d.machineOf(id); ok {
		return m.ID
	}
	return id
}

func directoryOf(p string) string {
	if canonical, err := CanonicalCwd(p); err == nil {
		return canonical
	}
	return p
}

// Qualify canonicalizes a workspace's directory and computes its stable ID on machine.
func Qualify(machine string, w proto.Workspace) proto.Workspace {
	w.Cwd = directoryOf(w.Cwd)
	if w.Source == "" {
		w.Source = "workspace"
	}
	if w.SourceID == "" {
		w.SourceID = w.ID
	}
	if w.SourceID == "" {
		w.SourceID = w.Cwd
	}
	identity := machine + "\x00" + w.Source + "\x00" + w.SourceID
	if w.Source == "codex_app" || w.Source == proto.SourceClaudeDesktop {
		// A native desktop project can have several roots, each selectable.
		identity += "\x00" + CwdKey(w.Cwd)
	}
	sum := sha256.Sum256([]byte(identity))
	w.ID, w.MachineID = "ws_"+hex.EncodeToString(sum[:12]), machine
	return w
}

func sessionDirectory(s proto.Session) string {
	if s.WorkspaceCwd != "" {
		return directoryOf(s.WorkspaceCwd)
	}
	return directoryOf(s.Cwd)
}

func (d *Domain) workspaceSessions(machine string) ([]proto.Session, int) {
	named := map[string]bool{}
	return d.deps.SessionsWhere(machine, func(sess *proto.Session) bool {
		dir := cmp.Or(sess.WorkspaceCwd, sess.Cwd)
		if dir == "" || named[dir] {
			return false
		}
		named[dir] = true
		return true
	})
}

// ForSession creates a session-directory workspace entry for a session on machine.
func ForSession(machine string, s proto.Session) proto.Workspace {
	title := s.SpaceName
	if title == "" {
		title = s.Cwd
	}
	cwd := sessionDirectory(s)
	return Qualify(machine, proto.Workspace{Source: "session-directory", SourceID: cwd, Title: title, Cwd: cwd})
}

type discoveryError struct {
	MachineID string `json:"machine_id"`
	Error     string `json:"error"`
}

// HandleGet serves GET /api/v1/workspaces.
func (d *Domain) HandleGet(w http.ResponseWriter, r *http.Request) {
	l := d.deps.RequestLang(r)
	store := d.deps.Store()
	if store == nil {
		apierr.WriteCode(w, 503, "not_supported", i18n.Err("hub-workspaces.err_no_store"))
		return
	}
	d.discoverMu.Lock()
	defer d.discoverMu.Unlock()
	cached, err := store.ListWorkspaceSnapshots(r.Context())
	if err != nil {
		apierr.Write(w, 503, err)
		return
	}
	// Keep the newest raw snapshot per effective machine. Decode and qualify it only when discovery needs a fallback.
	byMachine := map[string]managerstore.WorkspaceSnapshotRow{}
	for _, row := range cached {
		machine := d.EffectiveMachine(row.MachineID)
		if previous, ok := byMachine[machine]; ok {
			// Windows can stamp successive snapshots with the same clock value.
			// On a tie, the current machine's catalog supersedes an absorbed alias.
			if row.UpdatedAt.Before(previous.UpdatedAt) || (row.UpdatedAt.Equal(previous.UpdatedAt) && (previous.MachineID == machine || row.MachineID != machine)) {
				continue
			}
		}
		byMachine[machine] = row
	}
	type discovered struct {
		machine      Machine
		workspaces   []proto.Workspace
		err          error
		at           time.Time
		sourceErrors []proto.WorkspaceSourceError
	}
	machines := d.deps.Machines()
	results := make(chan discovered, len(machines))
	for _, m := range machines {
		go func(m Machine) {
			v := discovered{machine: m, at: d.deps.Clock().UTC()}
			if !d.machineOnline(m.ID) {
				results <- v
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
			defer cancel()
			var response proto.WorkspacesResponse
			v.err = d.deps.NodeCall(ctx, m.ID, "workspaces.list", map[string]any{}, &response)
			v.sourceErrors = response.Errors
			if v.err == nil {
				v.workspaces = make([]proto.Workspace, 0, len(response.Workspaces))
				for _, item := range response.Workspaces {
					item = Qualify(m.ID, item)
					item.Online = true
					item.LastSeen = v.at.Format(time.RFC3339Nano)
					v.workspaces = append(v.workspaces, item)
				}
			}
			results <- v
		}(m)
	}
	out := []proto.Workspace{}
	errs := []discoveryError{}
	known := map[string]bool{}
	for range machines {
		result := <-results
		m := result.machine
		online := d.machineOnline(m.ID)
		entries := result.workspaces
		if entries == nil {
			if old, ok := byMachine[m.ID]; ok {
				if err := json.Unmarshal(old.Data, &entries); err != nil {
					errs = append(errs, discoveryError{m.ID, i18n.T(l, "hub-workspaces.err_snapshot_read")})
				} else {
					for i := range entries {
						entries[i] = Qualify(m.ID, entries[i])
					}
				}
			}
		}
		if len(result.sourceErrors) > 0 {
			failed := map[string]bool{}
			present := map[string]bool{}
			for _, item := range entries {
				present[item.ID] = true
			}
			for _, failure := range result.sourceErrors {
				failed[failure.Source] = true
				errs = append(errs, discoveryError{m.ID, failure.Source + ": " + failure.Error})
			}
			if old, ok := byMachine[m.ID]; ok {
				var previous []proto.Workspace
				if json.Unmarshal(old.Data, &previous) == nil {
					for _, item := range previous {
						item = Qualify(m.ID, item)
						if failed[item.Source] && !present[item.ID] {
							item.Available = false
							entries = append(entries, item)
						}
					}
				}
			}
		}
		for i := range entries {
			entries[i] = Qualify(m.ID, entries[i])
			entries[i].Online = online
			if result.err != nil || !online {
				entries[i].Available = false
			}
		}
		if result.err != nil {
			errs = append(errs, discoveryError{m.ID, i18n.Localize(result.err, l)})
		}
		sessions, listed := d.workspaceSessions(m.ID)
		containsDirectory := func(cwd string) bool {
			for _, item := range entries {
				if CwdKey(item.Cwd) == CwdKey(cwd) {
					return true
				}
			}
			return false
		}
		for _, session := range sessions {
			if sessionDirectory(session) == "" || containsDirectory(sessionDirectory(session)) {
				continue
			}
			item := ForSession(m.ID, session)
			item.Online, item.Available = online, online
			if online {
				item.LastSeen = result.at.Format(time.RFC3339Nano)
			}
			entries = append(entries, item)
		}
		// Persist the merged directory catalog, not only spaces that still have a host terminal.
		if online && (result.err == nil || listed > 0) {
			raw, _ := json.Marshal(entries)
			if err := store.SaveWorkspaceSnapshot(r.Context(), m.ID, raw); err != nil {
				errs = append(errs, discoveryError{m.ID, i18n.T(l, "hub-workspaces.err_snapshot_save")})
			}
		}
		for _, item := range entries {
			if !known[item.ID] {
				known[item.ID] = true
				out = append(out, item)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].MachineID != out[j].MachineID {
			return out[i].MachineID < out[j].MachineID
		}
		return out[i].ID < out[j].ID
	})
	apierr.WriteJSON(w, map[string]any{"workspaces": out, "errors": errs})
}

// CanonicalCwd normalizes remote path syntax without consulting the hub filesystem.
// The node must resolve symlinks and verify the directory.
func CanonicalCwd(cwd string) (string, error) {
	if len(cwd) > MaxPathBytes || strings.ContainsRune(cwd, 0) || !utf8.ValidString(cwd) {
		return "", ErrPath
	}
	if len(cwd) >= 2 && ((cwd[0] >= 'a' && cwd[0] <= 'z') || (cwd[0] >= 'A' && cwd[0] <= 'Z')) && cwd[1] == ':' {
		if len(cwd) < 3 || (cwd[2] != '/' && cwd[2] != '\\') {
			return "", ErrPath
		}
		return strings.ToLower(cwd[:2]) + path.Clean(strings.ReplaceAll(cwd[2:], "\\", "/")), nil
	}
	if strings.HasPrefix(cwd, "\\\\") || strings.HasPrefix(cwd, "//") {
		parts := strings.Split(strings.ReplaceAll(cwd[2:], "\\", "/"), "/")
		if len(parts) < 2 || parts[0] == "" || parts[1] == "" || parts[0] == "." || parts[0] == ".." || parts[1] == "." || parts[1] == ".." {
			return "", ErrPath
		}
		root := "//" + strings.ToLower(parts[0]) + "/" + strings.ToLower(parts[1])
		rest := path.Clean("/" + strings.Join(parts[2:], "/"))
		if rest == "/" {
			return root, nil
		}
		return root + rest, nil
	}
	if !path.IsAbs(cwd) {
		return "", ErrPath
	}
	return path.Clean(cwd), nil
}

// CwdKey compares remote Windows directories without changing their displayed
// spelling. POSIX paths remain case-sensitive, even when the hub runs on Windows.
func CwdKey(cwd string) string {
	canonical, err := CanonicalCwd(cwd)
	if err != nil {
		return cwd
	}
	drive := len(canonical) >= 3 && canonical[0] >= 'a' && canonical[0] <= 'z' && canonical[1] == ':' && canonical[2] == '/'
	if strings.HasPrefix(canonical, "//") || drive {
		return strings.ToLower(canonical)
	}
	return canonical
}
