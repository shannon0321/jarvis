package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/logicalindex"
	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type logicalConversationStore interface {
	LogicalConversation(context.Context, string, string) (*managerstore.LogicalConversation, error)
	LogicalConversations(context.Context) ([]managerstore.LogicalConversation, error)
	AdoptConversationAliases(context.Context, string, string, string, string, string, []string) error
	WithConversationEpoch(context.Context, string, string, int64, func(*managerstore.LogicalConversation) error) error
	BeginConversationSwitch(context.Context, string, string, managerstore.ConversationSwitch) error
	PrepareConversationSegment(context.Context, string, string, string, conversationlog.Segment, int) error
	ActivateConversationSegment(context.Context, string, string, string, int64) error
	ResolveConversationSwitch(context.Context, string, string, string, string, string) error
	ConversationSwitch(context.Context, string, string, string) (*managerstore.ConversationSwitch, error)
	ObserveConversationSource(context.Context, string, string, string) error
	ObserveConversationRevision(context.Context, string, string, int64) error
	ConversationSegmentClosed(context.Context, string) error
	EnqueueConversationInput(context.Context, string, string, string, int64, json.RawMessage) error
	ConversationInputReceipt(context.Context, string, string, string, json.RawMessage) (string, error)
	ClaimConversationInput(context.Context, string, string, int64) (*managerstore.ConversationInput, error)
}

type logicalSwitchStore interface {
	ReserveConversationInput(context.Context, string, string, int64, string) (*managerstore.ConversationInput, error)
	ResolveConversationDelivery(context.Context, string, string, managerstore.ConversationInput, string, string) error
	RequeueConversationInput(context.Context, string, string, managerstore.ConversationInput, string) error
	RecordConversationPreparedCandidate(context.Context, managerstore.ConversationPreparedCandidate) error
	ConversationPreparedCandidates(context.Context) ([]managerstore.ConversationPreparedCandidate, error)
	ConversationPreparedCandidateDone(context.Context, string, string) error
	logicalConversationStore
	PutConversationHandoff(context.Context, string, string, string, json.RawMessage) error
	ConversationPreparation(context.Context, string, string, string) (json.RawMessage, string, error)
	DispatchConversationPreparation(context.Context, string, string, string, string) (bool, error)
	ReleaseConversationPreparation(context.Context, string, string, string, string) error
	DispatchConversationInput(context.Context, string, string, string, int64, string) (bool, error)
	ObserveConversationInput(context.Context, string, string, string, int64, bool) error
	ConversationInputState(context.Context, string, string, string) (string, error)
	ClaimConversationPreparation(context.Context, string, string, string) (bool, error)
	ConversationUnresolvedInput(context.Context, string, string) (*managerstore.ConversationInput, error)
	ConversationInputPending(context.Context, string, string) (bool, error)
	ConversationClosures(context.Context) ([][2]string, error)
	ConversationClosureDone(context.Context, string, string) error
}

type logicalModesStore interface {
	SetConversationSegmentModes(context.Context, string, string, int64, string, *string, *string, *string) error
}
type logicalSourceKey struct{}
type logicalHistoryOnlyKey struct{}

type logicalDeviceState struct {
	wake    func(string, string)
	send    func(context.Context, logicalSwitchStore, *managerstore.LogicalConversation, *managerstore.ConversationInput, mainHandoff, *json.RawMessage) error
	mu      sync.Mutex
	cache   logicalindex.Cache
	running map[[2]string]bool
	watches map[[2]string]json.RawMessage
}

// Reads may use a short-lived projection index. Authority and execution never do:
// logicalCall and logicalCaller always consult the store and its epoch locks.
func (s *Service) logicalIndex() ([]managerstore.LogicalConversation, map[[2]string]*managerstore.LogicalConversation, error) {
	st, ok := s.store().(logicalConversationStore)
	if !ok {
		return nil, nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return s.logical.cache.Read(ctx, st, time.Now)
}

func (s *Service) logicalChanged() { s.logical.cache.Invalidate() }

// Optional capabilities belong to physicalDevices because embedding only promotes the Devices interface.
type logicalDevices struct {
	Devices
	s *Service
}

func (s *Service) physicalDevices() Devices {
	if d, ok := s.devs.(*logicalDevices); ok {
		return d.Devices
	}
	return s.devs
}

func (d *logicalDevices) Has(machine string) bool {
	return d.Devices.Has(machine) || logicalindex.Rooted(d.s.logicalIndex, machine)
}

func (d *logicalDevices) Canonical(machine string) string {
	if logicalindex.Rooted(d.s.logicalIndex, machine) {
		return machine
	}
	return d.Devices.Canonical(machine)
}

func (d *logicalDevices) List() []devicewire.Summary {
	out := d.Devices.List()
	rows, _, err := d.s.logicalIndex()
	if err != nil {
		return out
	}
	seen := map[string]bool{}
	for i := range out {
		seen[out[i].ID] = true
		if !out[i].Online {
			if _, ok := d.liveTarget(out[i].ID); ok {
				out[i].Online = true
			}
		}
	}
	for _, c := range rows {
		if seen[c.MachineID] {
			continue
		}
		if active, ok := c.Active(); ok {
			if m, ok := d.Devices.Summary(active.MachineID); ok {
				m.ID = c.MachineID
				out = append(out, m)
				seen[c.MachineID] = true
			}
		}
	}
	return out
}

func (d *logicalDevices) Summary(machine string) (devicewire.Summary, bool) {
	if m, ok := d.Devices.Summary(machine); ok {
		m.ID = d.Canonical(machine)
		if !m.Online {
			if _, live := d.liveTarget(machine); live {
				m.Online = true
			}
		}
		return m, true
	}
	if a, ok := logicalindex.ActiveOn(d.s.logicalIndex, machine); ok {
		m, found := d.Devices.Summary(a.MachineID)
		m.ID = machine
		return m, found
	}
	return devicewire.Summary{}, false
}

func (d *logicalDevices) Shown(machine string) (devicewire.Shown, bool) {
	if target, ok := d.liveTarget(machine); ok {
		return d.Devices.Shown(target)
	}
	if shown, ok := d.Devices.Shown(machine); ok {
		return shown, true
	}
	if a, ok := logicalindex.ActiveOn(d.s.logicalIndex, machine); ok {
		return d.Devices.Shown(a.MachineID)
	}
	return devicewire.Shown{}, false
}

func (d *logicalDevices) ConnectedAt(machine string) time.Time {
	if target, ok := d.liveTarget(machine); ok {
		return d.Devices.ConnectedAt(target)
	}
	if d.Devices.Has(machine) {
		return d.Devices.ConnectedAt(machine)
	}
	if a, ok := logicalindex.ActiveOn(d.s.logicalIndex, machine); ok {
		return d.Devices.ConnectedAt(a.MachineID)
	}
	return time.Time{}
}

func (d *logicalDevices) Session(machine, session string) (row proto.Session, found bool) {
	defer func() {
		if settings, _ := d.s.settingsLastGood(context.Background()); found && session == settings.Main {
			row.SetForkSupport(false)
		}
	}()
	_, index, err := d.s.logicalIndex()
	if err != nil {
		return proto.Session{}, false
	}
	c, err := d.s.physicalLogicalIndex(index, machine, session)
	if err != nil {
		return proto.Session{}, false
	}
	if c != nil {
		if machine != c.MachineID || session != c.SessionID {
			return proto.Session{}, false
		}
		if a, ok := c.Active(); ok {
			row, found := d.Devices.Session(a.MachineID, a.SessionID)
			if !found {
				row = proto.Session{Status: proto.StatusOffline, Assistant: true}
			}
			row = a.ProjectSession(row)
			row.MachineID, row.SessionID = c.MachineID, c.SessionID
			if c.Epoch > 1 {
				row.Rev = c.Revision
			}
			return row, true
		}
		return proto.Session{}, false
	}
	return d.Devices.Session(machine, session)
}

func (d *logicalDevices) Sessions(machine string) ([]proto.Session, bool) {
	rows, index, err := d.s.logicalIndex()
	if err != nil {
		return nil, false
	}
	physical, known := d.Devices.Sessions(machine)
	settings, _ := d.s.settingsLastGood(context.Background())
	out := make([]proto.Session, 0, len(physical))
	for _, row := range physical {
		c, err := d.s.physicalLogicalIndex(index, machine, row.SessionID)
		if err == nil && c == nil {
			if row.SessionID == settings.Main {
				row.SetForkSupport(false)
			}
			out = append(out, row)
		}
	}
	for _, c := range rows {
		if c.MachineID == machine {
			if row, ok := d.Session(machine, c.SessionID); ok {
				out = append(out, row)
				known = true
			}
		}
	}
	return out, known
}

func (d *logicalDevices) AppendSessions(dst []proto.Session, machine string) ([]proto.Session, bool) {
	list, ok := d.Sessions(machine)
	return append(dst, list...), ok
}

func (d *logicalDevices) SessionsWhere(machine string, keep func(*proto.Session) bool) ([]proto.Session, bool) {
	list, ok := d.Sessions(machine)
	out := list[:0]
	for i := range list {
		if keep(&list[i]) {
			out = append(out, list[i])
		}
	}
	return out, ok
}

func (d *logicalDevices) Watched(machine, session string) bool {
	d.s.logical.mu.Lock()
	_, ok := d.s.logical.watches[[2]string{machine, session}]
	d.s.logical.mu.Unlock()
	return ok || d.Devices.Watched(machine, session)
}

func (d *logicalDevices) CallNode(ctx context.Context, machine, method string, raw json.RawMessage) (json.RawMessage, error) {
	if ctx.Value(logicalSourceKey{}) == nil {
		if out, handled, err := d.s.logicalCall(ctx, machine, method, raw); handled {
			return out, err
		}
	}
	return d.Devices.CallNode(ctx, machine, method, raw)
}

func (d *logicalDevices) Request(ctx context.Context, method string, raw json.RawMessage) (any, bool, error) {
	if method == devicewire.MethodCall && ctx.Value(logicalSourceKey{}) == nil {
		var p devicewire.NodeCall
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, true, err
		}
		if out, handled, err := d.s.logicalCall(context.WithValue(ctx, logicalTransportKey{}, p), p.MachineID, p.Method, p.Params); handled {
			return out, true, err
		}
	}
	return d.Devices.Request(ctx, method, raw)
}

func (d *logicalDevices) Follow(ctx context.Context, machine, session string, on bool) error {
	st, ok := d.s.store().(logicalConversationStore)
	if !ok {
		return d.Devices.Follow(ctx, machine, session, on)
	}
	c, err := d.s.physicalLogicalConversation(ctx, st, machine, session)
	if err != nil {
		return err
	}
	if c == nil {
		return d.Devices.Follow(ctx, machine, session, on)
	}
	if c.Deleted {
		return managerstore.ErrConversationDeleted
	}
	if c.MachineID != machine || c.SessionID != session {
		return logicalRefusal(ctx, "private_segment")
	}
	a, ok := c.Active()
	if !ok {
		return errors.New("conversation has no active segment")
	}
	return d.Devices.Follow(ctx, a.MachineID, a.SessionID, on)
}

// A refused send is held under the physical segment cloneLogicalParams addressed (logicalindex/held.go).
func (d *logicalDevices) HeldMessages(machine string, lang i18n.Lang) map[string][]proto.UndeliveredMessage {
	return logicalindex.Held(machine, lang, d.s.logicalIndex, d.s.physicalAliases, d.Devices.HeldMessages)
}

func (d *logicalDevices) HeldRetry(ctx context.Context, sid, msg string) (bool, error) {
	return logicalindex.HeldAct(ctx, d.s.logicalIndex, sid, msg, d.Devices.HeldRetry)
}

func (d *logicalDevices) HeldDelete(ctx context.Context, sid, msg string) (bool, error) {
	return logicalindex.HeldAct(ctx, d.s.logicalIndex, sid, msg, d.Devices.HeldDelete)
}

// wakeHeldBehind looks at once at the held messages a card of machine's session kept waiting (segmentBlocked): the
// session's own and those of the physical segments of the logical conversation it roots, not every machine's. A card
// of no session wakes them all.
func (s *Service) wakeHeldBehind(machine, session string) {
	if session == "" {
		s.devs.HeldWake()
		return
	}
	targets := map[string][]string{machine: {session}}
	if _, index, _ := s.logicalIndex(); index != nil {
		if c := index[[2]string{machine, session}]; c != nil {
			for _, seg := range c.Segments {
				if !slices.Contains(targets[seg.MachineID], seg.SessionID) {
					targets[seg.MachineID] = append(targets[seg.MachineID], seg.SessionID)
				}
			}
		}
	}
	for m, sessions := range targets {
		s.devs.HeldWakeSessions(m, sessions)
	}
}

// A held send names the physical segment it reached; cards are keyed by its logical root (logical_authority.go).
func (s *Service) segmentBlocked(machine, session string) bool {
	_, index, _ := s.logicalIndex()
	c, _ := s.physicalLogicalIndex(index, machine, session)
	return s.blockingInteraction(machine, session) || c != nil && s.blockingInteraction(c.MachineID, c.SessionID)
}

// switchPhase is how far conversation session is on its way to its next native segment: "preparing" while the node makes
// it, "active" from then until it has taken its first turn, "" with no switch open.
func (s *Service) switchPhase(machine, session string) string {
	_, index, _ := s.logicalIndex()
	if c, _ := s.physicalLogicalIndex(index, machine, session); c != nil && c.Switch != nil {
		return c.Switch.Phase
	}
	return ""
}

// The manager retains the root bus destination when its original computer disappears.
func (s *Service) ProjectNodeStates(st devicewire.States) devicewire.States {
	rows, _, err := s.logicalIndex()
	if err != nil {
		return st
	}
	index := map[string]int{}
	physicalStates := map[string]devicewire.State{}
	for i, state := range st.Machines {
		index[state.Machine.ID] = i
		physicalStates[state.Machine.ID] = state
	}
	// Work on copies: the devices' snapshots may be concurrently read elsewhere.
	st.Machines = append([]devicewire.State(nil), st.Machines...)
	for _, c := range rows {
		a, ok := c.Active()
		if !ok {
			continue
		}
		target, known := physicalStates[a.MachineID]
		if !known {
			if physical := s.physicalDevices(); physical != nil {
				target, known = physicalStates[physical.Canonical(a.MachineID)]
			}
		}
		if !known {
			continue
		}
		if source, exists := index[c.MachineID]; exists {
			if !st.Machines[source].Connected && target.Connected {
				st.Machines[source].Connected = true
				st.Machines[source].ConnectedAt = target.ConnectedAt
				st.Machines[source].Machine.Online = true
			}
			continue
		}
		state := target
		state.Machine.ID = c.MachineID
		state.TransportFor = target.Machine.ID
		state.Config = nil
		state.Derived = true
		st.Machines = append(st.Machines, state)
		index[c.MachineID] = len(st.Machines) - 1
	}
	return st
}

// A logical conversation can use its active segment's transport when its source disconnects.
func (d *logicalDevices) liveTarget(machine string) (string, bool) {
	if source, ok := d.Devices.Summary(machine); ok && source.Online {
		return "", false
	}
	rows, _, err := d.s.logicalIndex()
	if err != nil {
		return "", false
	}
	for _, c := range rows {
		if c.MachineID != machine {
			continue
		}
		if a, ok := c.Active(); ok && a.MachineID != machine {
			if target, found := d.Devices.Summary(a.MachineID); found && target.Online {
				return a.MachineID, true
			}
		}
	}
	return "", false
}
