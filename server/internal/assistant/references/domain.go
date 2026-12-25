// Package references provides a read-only batch resolver for inline entity
// references written in the main assistant conversation (to-dos, agents,
// decisions, and task plans). It resolves exact IDs and prefixes across
// machines, outside paginated session lists, and across archived/offline
// snapshots without mutating durable state or auto-restoring archived sessions.
package references

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	// MaxBatchItems bounds one batch resolution request.
	MaxBatchItems = 50
	// MaxCandidates bounds how many candidates one query returns.
	MaxCandidates = 20

	agentArchivesSettingKey = "sessions.archived"
	minAgentPrefixLen       = 8
	maxAgentQueryLen        = 128
)

// Store reads durable records directly without mutating any table or setting.
type Store interface {
	Setting(ctx context.Context, key string, out any) (bool, error)
	ExternalDecision(ctx context.Context, id string) (db.ExternalDecision, bool, error)
	TaskPlan(ctx context.Context, id string) (*db.TaskPlanRow, error)
	ListTodos(ctx context.Context) ([]db.TodoRow, error)
	ListAllTodoAgents(ctx context.Context) ([]db.TodoAgentRow, error)
	ListTodoSupervision(ctx context.Context) ([]db.TodoSupervisionRow, error)
}

var _ Store = (*db.DB)(nil)

// TodoAgentEntry is a historical agent link stored on a to-do.
type TodoAgentEntry struct {
	MachineID string
	SessionID string
	Title     string
	UpdatedAt time.Time
}

// TodoEntry is a read-only to-do snapshot visible to the owning manager.
type TodoEntry struct {
	ID        string
	Title     string
	PlanID    string
	Done      bool
	Status    string
	MachineID string
	UpdatedAt time.Time
	Agents    []TodoAgentEntry
}

// PlanTaskEntry is the subset of a task plan's item needed for reference lookup.
type PlanTaskEntry struct {
	Title     string `json:"title"`
	TodoID    string `json:"todo_id"`
	ReuseTodo string `json:"reuse_todo"`
}

// PlanRecord is a read-only task plan record.
type PlanRecord struct {
	ID           string
	Conversation string
	State        string
	Tasks        []PlanTaskEntry
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// Source supplies live in-memory manager state without mutating archives or
// sessions. Every method is strictly read-only.
type Source interface {
	Machines(ctx context.Context) (list []assistantwire.Device, complete bool)
	Sessions(ctx context.Context, machineID string) (list []proto.Session, complete bool, err error)
	IsDeleted(ctx context.Context, machineID, sessionID string) bool
}

// MemoryFallback optionally supplies in-memory to-dos and plans when Store is nil.
type MemoryFallback interface {
	Todos(ctx context.Context) (list []TodoEntry, complete bool, err error)
	Plan(ctx context.Context, id string) (*PlanRecord, bool, error)
}

// Clock returns the current time for evaluating time-dependent states such as
// expired decision snoozes.
type Clock interface{ Now() time.Time }

type wallClock struct{}

func (wallClock) Now() time.Time { return time.Now() }

// Dependencies are the collaborators injected into Domain.
type Dependencies struct {
	Store  func() Store
	Source Source
	Clock  Clock
	Logf   func(string, ...any)
}

// Domain resolves entity references inside one manager's permission boundary.
type Domain struct {
	store  func() Store
	source Source
	clock  Clock
	logf   func(string, ...any)
}

// New constructs a read-only reference resolution domain.
func New(deps Dependencies) *Domain {
	d := &Domain{
		store:  deps.Store,
		source: deps.Source,
		clock:  deps.Clock,
		logf:   deps.Logf,
	}
	if d.store == nil {
		d.store = func() Store { return nil }
	}
	if d.clock == nil {
		d.clock = wallClock{}
	}
	if d.logf == nil {
		d.logf = func(string, ...any) {}
	}
	return d
}

// archivedRecord mirrors assistant's persisted sessions.archived JSON shape
// for strictly read-only inspection without triggering auto-restore.
type archivedRecord struct {
	Session   proto.Session `json:"session"`
	Archived  bool          `json:"archived"`
	ChangedAt time.Time     `json:"changed_at"`
}

// batchCache avoids repeated reads of the same inventory within one request.
type batchCache struct {
	todosLoaded bool
	todos       []TodoEntry
	todosOK     bool

	machinesLoaded bool
	machines       []assistantwire.Device
	machinesOK     bool

	archivesLoaded bool
	archives       map[string]archivedRecord
	archivesOK     bool

	sessions map[string]machineSessionSnap
}

type machineSessionSnap struct {
	rows     []agentSnap
	complete bool
}

type agentSnap struct {
	machineID   string
	machineName string
	sessionID   string
	aliases     []string
	title       string
	status      string
	archived    bool
	offline     bool
	todoID      string
	updatedAt   time.Time
}

// Error is a typed refusal surfaced through HTTP status + stable code.
type Error struct {
	Status int
	Code   string
	Err    error
}

func (e *Error) Error() string { return e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

const (
	CodeInvalid   = "references_invalid"
	CodeForbidden = "references_forbidden"
)

func invalid(msg string) error {
	return &Error{Status: http.StatusBadRequest, Code: CodeInvalid, Err: errors.New(msg)}
}

// Resolve answers a batch of entity reference queries in request order.
func (d *Domain) Resolve(ctx context.Context, req assistantwire.ReferencesResolveRequest) (assistantwire.ReferencesResolveResponse, error) {
	if len(req.Items) > MaxBatchItems {
		return assistantwire.ReferencesResolveResponse{}, invalid("batch exceeds maximum of 50 items")
	}
	for _, item := range req.Items {
		if !validKind(item.Kind) {
			return assistantwire.ReferencesResolveResponse{}, invalid("unsupported reference kind: " + item.Kind)
		}
		if strings.TrimSpace(item.Raw) == "" {
			return assistantwire.ReferencesResolveResponse{}, invalid("reference raw value is required")
		}
	}
	out := make([]assistantwire.ReferenceResult, len(req.Items))
	cache := &batchCache{sessions: map[string]machineSessionSnap{}}
	for i, q := range req.Items {
		q.Raw = strings.TrimSpace(q.Raw)
		q.Machine = strings.TrimSpace(q.Machine)
		switch q.Kind {
		case assistantwire.ReferenceKindTodo:
			out[i] = d.resolveTodo(ctx, q, cache)
		case assistantwire.ReferenceKindAgent:
			out[i] = d.resolveAgent(ctx, q, cache)
		case assistantwire.ReferenceKindDecision:
			out[i] = d.resolveDecision(ctx, q)
		case assistantwire.ReferenceKindPlan:
			out[i] = d.resolvePlan(ctx, q, cache)
		}
	}
	return assistantwire.ReferencesResolveResponse{Results: out}, nil
}

func validKind(kind string) bool {
	switch kind {
	case assistantwire.ReferenceKindTodo, assistantwire.ReferenceKindAgent,
		assistantwire.ReferenceKindDecision, assistantwire.ReferenceKindPlan:
		return true
	default:
		return false
	}
}

func (d *Domain) loadTodos(ctx context.Context, cache *batchCache) ([]TodoEntry, bool) {
	if cache.todosLoaded {
		return cache.todos, cache.todosOK
	}
	cache.todosLoaded = true
	if st := d.store(); st != nil {
		rows, err := st.ListTodos(ctx)
		if err != nil {
			d.logf("references: todos: %v", err)
			return nil, false
		}
		agentsByTodo := map[string][]TodoAgentEntry{}
		machineByTodo := map[string]string{}
		if agentRows, err := st.ListAllTodoAgents(ctx); err == nil {
			for _, a := range agentRows {
				if machineByTodo[a.TodoID] == "" || a.ReleasedAt == nil {
					machineByTodo[a.TodoID] = a.MachineID
				}
				at := a.LinkedAt
				if a.ReleasedAt != nil && a.ReleasedAt.After(at) {
					at = *a.ReleasedAt
				}
				agentsByTodo[a.TodoID] = append(agentsByTodo[a.TodoID], TodoAgentEntry{
					MachineID: a.MachineID,
					SessionID: a.SessionID,
					Title:     a.Title,
					UpdatedAt: at,
				})
			}
		} else {
			d.logf("references: todo agents: %v", err)
		}
		supState := map[string]string{}
		if supRows, err := st.ListTodoSupervision(ctx); err == nil {
			for _, s := range supRows {
				if s.State != "" {
					supState[s.TodoID] = s.State
				}
			}
		}
		out := make([]TodoEntry, 0, len(rows))
		for _, t := range rows {
			status := "open"
			if t.DoneAt != nil {
				if t.DoneBy == db.DoneByCancelled || supState[t.ID] == "cancelled" {
					status = "cancelled"
				} else {
					status = "done"
				}
			} else if t.StartError != "" {
				status = "failed"
			} else if stName := supState[t.ID]; stName != "" {
				status = stName
			}
			out = append(out, TodoEntry{
				ID:        t.ID,
				Title:     t.Title,
				PlanID:    t.PlanID,
				Done:      t.DoneAt != nil,
				Status:    status,
				MachineID: machineByTodo[t.ID],
				UpdatedAt: cmp.Or(t.UpdatedAt, t.CreatedAt),
				Agents:    agentsByTodo[t.ID],
			})
		}
		cache.todos = out
		cache.todosOK = true
		return out, true
	}
	if mem, ok := d.source.(MemoryFallback); ok {
		list, complete, err := mem.Todos(ctx)
		if err != nil {
			d.logf("references: todos: %v", err)
			return nil, false
		}
		cache.todos = list
		cache.todosOK = complete
		return list, complete
	}
	return nil, false
}

func (d *Domain) loadMachines(ctx context.Context, cache *batchCache) ([]assistantwire.Device, bool) {
	if cache.machinesLoaded {
		return cache.machines, cache.machinesOK
	}
	cache.machinesLoaded = true
	if d.source == nil {
		return nil, false
	}
	list, ok := d.source.Machines(ctx)
	cache.machines = list
	cache.machinesOK = ok
	return list, ok
}

func (d *Domain) loadArchives(ctx context.Context, cache *batchCache) (map[string]archivedRecord, bool) {
	if cache.archivesLoaded {
		return cache.archives, cache.archivesOK
	}
	cache.archivesLoaded = true
	st := d.store()
	if st == nil {
		return nil, true
	}
	records := map[string]archivedRecord{}
	if _, err := st.Setting(ctx, agentArchivesSettingKey, &records); err != nil {
		d.logf("references: archives: %v", err)
		return nil, false
	}
	cache.archives = records
	cache.archivesOK = true
	return records, true
}

func (d *Domain) resolveTodo(ctx context.Context, q assistantwire.ReferenceQuery, cache *batchCache) assistantwire.ReferenceResult {
	res := assistantwire.ReferenceResult{
		Kind:   assistantwire.ReferenceKindTodo,
		Raw:    q.Raw,
		Status: assistantwire.ReferenceStatusNotFound,
	}
	lower := strings.ToLower(q.Raw)
	if !strings.HasPrefix(lower, "todo_") || !isHex(lower[len("todo_"):], 8, 16) {
		res.Complete = true
		return res
	}
	todos, complete := d.loadTodos(ctx, cache)
	res.Complete = complete
	if !complete && len(todos) == 0 {
		return res
	}
	var exact []TodoEntry
	var prefixed []TodoEntry
	for _, entry := range todos {
		idLower := strings.ToLower(entry.ID)
		if idLower == lower {
			exact = append(exact, entry)
		} else if strings.HasPrefix(idLower, lower) {
			prefixed = append(prefixed, entry)
		}
	}
	matches := exact
	isExact := len(exact) > 0
	if !isExact {
		matches = prefixed
	}
	if len(matches) == 0 {
		return res
	}
	slices.SortFunc(matches, func(a, b TodoEntry) int {
		if a.Done != b.Done {
			if !a.Done {
				return -1
			}
			return 1
		}
		if !a.UpdatedAt.Equal(b.UpdatedAt) {
			if a.UpdatedAt.After(b.UpdatedAt) {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.ID, b.ID)
	})
	truncated := false
	if len(matches) > MaxCandidates {
		matches = matches[:MaxCandidates]
		truncated = true
		res.Complete = false
	}
	cands := make([]assistantwire.ReferenceCandidate, len(matches))
	for i, m := range matches {
		cands[i] = todoCandidate(m)
	}
	if len(cands) == 1 && (isExact || (res.Complete && !truncated)) {
		res.Status = assistantwire.ReferenceStatusUnique
		res.Match = &cands[0]
		return res
	}
	res.Status = assistantwire.ReferenceStatusAmbiguous
	res.Candidates = cands
	return res
}

func todoCandidate(entry TodoEntry) assistantwire.ReferenceCandidate {
	status := entry.Status
	if status == "" {
		if entry.Done {
			status = "done"
		} else {
			status = "open"
		}
	}
	c := assistantwire.ReferenceCandidate{
		Kind:      assistantwire.ReferenceKindTodo,
		ID:        entry.ID,
		MachineID: entry.MachineID,
		Title:     entry.Title,
		Status:    status,
		Done:      entry.Done,
	}
	if !entry.UpdatedAt.IsZero() {
		c.UpdatedAt = entry.UpdatedAt.UTC().Format(time.RFC3339)
	}
	return c
}

func (d *Domain) resolveAgent(ctx context.Context, q assistantwire.ReferenceQuery, cache *batchCache) assistantwire.ReferenceResult {
	res := assistantwire.ReferenceResult{
		Kind:    assistantwire.ReferenceKindAgent,
		Raw:     q.Raw,
		Machine: q.Machine,
		Status:  assistantwire.ReferenceStatusNotFound,
	}
	if len(q.Raw) < minAgentPrefixLen || len(q.Raw) > maxAgentQueryLen || strings.ContainsAny(q.Raw, " \t\r\n") {
		res.Complete = true
		return res
	}
	machines, machinesComplete := d.loadMachines(ctx, cache)
	targets := machines
	if q.Machine != "" {
		matched, ok := matchMachine(machines, q.Machine)
		if !ok {
			// Strictly refuse cross-machine fallback when an explicit machine does not match.
			res.Complete = machinesComplete
			return res
		}
		targets = []assistantwire.Device{matched}
	}
	if len(targets) == 0 {
		res.Complete = machinesComplete
		return res
	}
	complete := machinesComplete
	archives, archivesOK := d.loadArchives(ctx, cache)
	if !archivesOK {
		complete = false
	}
	todos, _ := d.loadTodos(ctx, cache)

	lowerQuery := strings.ToLower(q.Raw)
	var exact []agentSnap
	var prefixed []agentSnap
	seen := map[[2]string]bool{}

	for _, m := range targets {
		snap := d.loadMachineSessions(ctx, m, archives, todos, cache)
		if !snap.complete {
			complete = false
		}
		for _, row := range snap.rows {
			key := [2]string{row.machineID, row.sessionID}
			if seen[key] {
				continue
			}
			isExactHit, isPrefixHit := matchSessionID(row, q.Raw, lowerQuery)
			if !isExactHit && !isPrefixHit {
				continue
			}
			seen[key] = true
			if isExactHit {
				exact = append(exact, row)
			} else {
				prefixed = append(prefixed, row)
			}
		}
	}
	res.Complete = complete
	matches := exact
	isExact := len(exact) > 0
	if !isExact {
		matches = prefixed
	}
	if len(matches) == 0 {
		return res
	}
	slices.SortFunc(matches, func(a, b agentSnap) int {
		if a.archived != b.archived {
			if !a.archived {
				return -1
			}
			return 1
		}
		if a.offline != b.offline {
			if !a.offline {
				return -1
			}
			return 1
		}
		if !a.updatedAt.Equal(b.updatedAt) {
			if a.updatedAt.After(b.updatedAt) {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(a.machineID, b.machineID), cmp.Compare(a.sessionID, b.sessionID))
	})
	if len(matches) > MaxCandidates {
		matches = matches[:MaxCandidates]
		res.Complete = false
	}
	cands := make([]assistantwire.ReferenceCandidate, len(matches))
	for i, m := range matches {
		cands[i] = agentCandidate(m)
	}
	// Never present a single hit as globally unique when coverage is incomplete,
	// except an exact full session ID on an explicitly specified machine (where
	// machine_id + session_id is a primary key and cannot collide with another row).
	if len(cands) == 1 && (res.Complete || (isExact && q.Machine != "")) {
		res.Status = assistantwire.ReferenceStatusUnique
		res.Match = &cands[0]
		return res
	}
	res.Status = assistantwire.ReferenceStatusAmbiguous
	res.Candidates = cands
	return res
}

func (d *Domain) loadMachineSessions(ctx context.Context, m assistantwire.Device, archives map[string]archivedRecord, todos []TodoEntry, cache *batchCache) machineSessionSnap {
	if snap, ok := cache.sessions[m.ID]; ok {
		return snap
	}
	machineOnline := m.Online || m.Reachable
	complete := machineOnline
	var live []proto.Session
	if d.source != nil {
		rows, ok, err := d.source.Sessions(ctx, m.ID)
		if err != nil {
			d.logf("references: sessions %s: %v", m.ID, err)
			complete = false
		} else {
			live = rows
			if !ok {
				complete = false
			}
		}
	} else {
		complete = false
	}
	name := cmp.Or(m.Name, m.ID)
	out := make([]agentSnap, 0, len(live))
	listed := map[string]bool{}

	for i := range live {
		row := live[i]
		if !sessionVisible(row) || (d.source != nil && d.source.IsDeleted(ctx, m.ID, row.SessionID)) {
			continue
		}
		archived := row.Archived
		if !row.Assistant && len(archives) > 0 {
			if rec, ok := archiveForRow(m.ID, row, archives); ok {
				archived = rec.Archived
			}
		}
		if row.Assistant && archived {
			continue
		}
		offline := !machineOnline || row.Status == proto.StatusOffline || row.State == proto.StateOffline
		status := sessionStatus(row, offline)
		todoID := ""
		if row.Todo != nil {
			todoID = row.Todo.ID
		}
		out = append(out, agentSnap{
			machineID:   m.ID,
			machineName: name,
			sessionID:   row.SessionID,
			aliases:     row.Aliases(),
			title:       sessionTitle(row),
			status:      status,
			archived:    archived,
			offline:     offline,
			todoID:      todoID,
			updatedAt:   row.UpdatedAt,
		})
		listed[row.SessionID] = true
		for _, alias := range row.Aliases() {
			listed[alias] = true
		}
	}

	// Read archive-only sessions (offline or outside node's retention window)
	// strictly read-only: never mutate or auto-restore archive entries.
	if len(archives) > 0 {
		for _, rec := range archives {
			row := rec.Session
			if row.MachineID != m.ID || row.SessionID == "" || row.Assistant {
				continue
			}
			if listed[row.SessionID] || hasListedAlias(row.Aliases(), listed) {
				continue
			}
			if !sessionVisible(row) || (d.source != nil && d.source.IsDeleted(ctx, m.ID, row.SessionID)) {
				continue
			}
			updated := row.UpdatedAt
			if updated.IsZero() {
				updated = rec.ChangedAt
			}
			out = append(out, agentSnap{
				machineID:   m.ID,
				machineName: name,
				sessionID:   row.SessionID,
				aliases:     row.Aliases(),
				title:       sessionTitle(row),
				status:      proto.StateOffline,
				archived:    rec.Archived,
				offline:     true,
				updatedAt:   updated,
			})
			listed[row.SessionID] = true
			for _, alias := range row.Aliases() {
				listed[alias] = true
			}
		}
	}

	// Historical todo-linked sessions no longer in live inventory or archive.
	for _, t := range todos {
		for _, a := range t.Agents {
			if a.MachineID != m.ID || a.SessionID == "" || listed[a.SessionID] {
				continue
			}
			if d.source != nil && d.source.IsDeleted(ctx, m.ID, a.SessionID) {
				continue
			}
			out = append(out, agentSnap{
				machineID:   m.ID,
				machineName: name,
				sessionID:   a.SessionID,
				title:       cmp.Or(strings.TrimSpace(a.Title), strings.TrimSpace(t.Title)),
				status:      proto.StateOffline,
				offline:     true,
				todoID:      t.ID,
				updatedAt:   a.UpdatedAt,
			})
			listed[a.SessionID] = true
		}
	}

	snap := machineSessionSnap{rows: out, complete: complete}
	cache.sessions[m.ID] = snap
	return snap
}

func hasListedAlias(aliases []string, listed map[string]bool) bool {
	for _, a := range aliases {
		if listed[a] {
			return true
		}
	}
	return false
}

func sessionVisible(row proto.Session) bool {
	return !row.HiddenByDirectory() && !row.IsDeleted()
}

func sessionStatus(row proto.Session, offline bool) string {
	if offline {
		return proto.StateOffline
	}
	return cmp.Or(row.FoldedState(), row.State, row.Status, proto.StateUnknown)
}

func sessionTitle(row proto.Session) string {
	return cmp.Or(strings.TrimSpace(row.Title), strings.TrimSpace(row.AgentLabel), strings.TrimSpace(row.Agent))
}

func archiveKey(machineID, sessionID string) string {
	raw, _ := json.Marshal([2]string{machineID, sessionID})
	return string(raw)
}

func archiveForRow(machineID string, row proto.Session, records map[string]archivedRecord) (archivedRecord, bool) {
	var best archivedRecord
	var ok bool
	for _, alias := range row.Aliases() {
		if r, found := records[archiveKey(machineID, alias)]; found {
			if !ok || r.ChangedAt.After(best.ChangedAt) {
				best, ok = r, true
			}
		}
	}
	if r, found := records[archiveKey(machineID, row.SessionID)]; found {
		if !ok || !best.ChangedAt.After(r.ChangedAt) {
			best, ok = r, true
		}
	}
	return best, ok
}

func matchMachine(machines []assistantwire.Device, query string) (assistantwire.Device, bool) {
	for _, m := range machines {
		if m.ID == query {
			return m, true
		}
	}
	for _, m := range machines {
		if strings.EqualFold(m.ID, query) || strings.EqualFold(m.Name, query) || (m.SSHHost != "" && strings.EqualFold(m.SSHHost, query)) {
			return m, true
		}
	}
	return assistantwire.Device{}, false
}

func matchSessionID(row agentSnap, raw, lower string) (exact, prefix bool) {
	if row.sessionID == raw || strings.EqualFold(row.sessionID, lower) {
		return true, false
	}
	for _, alias := range row.aliases {
		if alias == raw || strings.EqualFold(alias, lower) {
			return true, false
		}
	}
	if strings.HasPrefix(row.sessionID, raw) || strings.HasPrefix(strings.ToLower(row.sessionID), lower) {
		return false, true
	}
	for _, alias := range row.aliases {
		if strings.HasPrefix(alias, raw) || strings.HasPrefix(strings.ToLower(alias), lower) {
			return false, true
		}
	}
	return false, false
}

func agentCandidate(a agentSnap) assistantwire.ReferenceCandidate {
	c := assistantwire.ReferenceCandidate{
		Kind:        assistantwire.ReferenceKindAgent,
		ID:          a.sessionID,
		MachineID:   a.machineID,
		MachineName: a.machineName,
		Title:       a.title,
		Status:      a.status,
		Archived:    a.archived,
		Offline:     a.offline,
		TodoID:      a.todoID,
	}
	if !a.updatedAt.IsZero() {
		c.UpdatedAt = a.updatedAt.UTC().Format(time.RFC3339)
	}
	return c
}

func (d *Domain) resolveDecision(ctx context.Context, q assistantwire.ReferenceQuery) assistantwire.ReferenceResult {
	res := assistantwire.ReferenceResult{
		Kind:   assistantwire.ReferenceKindDecision,
		Raw:    q.Raw,
		Status: assistantwire.ReferenceStatusNotFound,
	}
	lower := strings.ToLower(q.Raw)
	if !strings.HasPrefix(lower, "odc_") || !isHex(lower[len("odc_"):], 12, 12) {
		res.Complete = true
		return res
	}
	st := d.store()
	if st == nil {
		return res
	}
	row, ok, err := st.ExternalDecision(ctx, lower)
	if err != nil {
		d.logf("references: decision %s: %v", lower, err)
		return res
	}
	res.Complete = true
	if !ok {
		return res
	}
	var card struct {
		Title string `json:"title"`
	}
	_ = json.Unmarshal(row.Card, &card)
	state := row.State
	now := d.clock.Now().UTC()
	if state == "snoozed" && row.SnoozeUntil != nil && !now.Before(*row.SnoozeUntil) {
		state = "pending"
	}
	cand := assistantwire.ReferenceCandidate{
		Kind:   assistantwire.ReferenceKindDecision,
		ID:     row.ID,
		Title:  strings.TrimSpace(card.Title),
		Status: state,
		TodoID: row.TodoID,
	}
	if !row.UpdatedAt.IsZero() {
		cand.UpdatedAt = row.UpdatedAt.UTC().Format(time.RFC3339)
	}
	res.Status = assistantwire.ReferenceStatusUnique
	res.Match = &cand
	return res
}

func (d *Domain) resolvePlan(ctx context.Context, q assistantwire.ReferenceQuery, cache *batchCache) assistantwire.ReferenceResult {
	res := assistantwire.ReferenceResult{
		Kind:   assistantwire.ReferenceKindPlan,
		Raw:    q.Raw,
		Status: assistantwire.ReferenceStatusNotFound,
	}
	lower := strings.ToLower(q.Raw)
	if !strings.HasPrefix(lower, "plan_") || !isHex(lower[len("plan_"):], 12, 12) {
		res.Complete = true
		return res
	}
	var entry *PlanRecord
	if st := d.store(); st != nil {
		row, err := st.TaskPlan(ctx, lower)
		if errors.Is(err, db.ErrTaskPlanNotFound) {
			res.Complete = true
			return res
		}
		if err != nil {
			d.logf("references: plan %s: %v", lower, err)
			return res
		}
		var tasks []PlanTaskEntry
		_ = json.Unmarshal(row.Tasks, &tasks)
		entry = &PlanRecord{
			ID:           row.ID,
			Conversation: row.Conversation,
			State:        row.State,
			Tasks:        tasks,
			CreatedAt:    row.CreatedAt,
			UpdatedAt:    row.UpdatedAt,
		}
	} else if mem, ok := d.source.(MemoryFallback); ok {
		p, ok, err := mem.Plan(ctx, lower)
		if err != nil {
			d.logf("references: plan %s: %v", lower, err)
			return res
		}
		if !ok || p == nil {
			res.Complete = true
			return res
		}
		entry = p
	} else {
		return res
	}
	res.Complete = true

	var todoIDs []string
	seenTodo := map[string]bool{}
	addTodo := func(id string) {
		if id != "" && !seenTodo[id] {
			seenTodo[id] = true
			todoIDs = append(todoIDs, id)
		}
	}
	title := ""
	for _, task := range entry.Tasks {
		if title == "" {
			title = strings.TrimSpace(task.Title)
		}
		addTodo(task.TodoID)
		addTodo(task.ReuseTodo)
	}
	todos, _ := d.loadTodos(ctx, cache)
	for _, t := range todos {
		if t.PlanID == entry.ID {
			addTodo(t.ID)
			if title == "" {
				title = strings.TrimSpace(t.Title)
			}
		}
	}
	cand := assistantwire.ReferenceCandidate{
		Kind:           assistantwire.ReferenceKindPlan,
		ID:             entry.ID,
		Title:          title,
		Status:         cmp.Or(entry.State, "open"),
		ConversationID: entry.Conversation,
		TodoIDs:        todoIDs,
	}
	if !entry.UpdatedAt.IsZero() {
		cand.UpdatedAt = entry.UpdatedAt.UTC().Format(time.RFC3339)
	} else if !entry.CreatedAt.IsZero() {
		cand.UpdatedAt = entry.CreatedAt.UTC().Format(time.RFC3339)
	}
	res.Status = assistantwire.ReferenceStatusUnique
	res.Match = &cand
	return res
}

func isHex(s string, minLen, maxLen int) bool {
	if len(s) < minLen || len(s) > maxLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}
