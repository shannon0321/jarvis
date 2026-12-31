package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/history"
	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type historyKey struct{ machine, session string }

const (
	conversationHistoryKey = "assistant.history"
	historyActiveProbe     = 30 * time.Second
	historyActiveWindow    = 5 * time.Minute
	historyQuietProbe      = 20 * time.Minute
	historyQuietJitter     = 10 * time.Minute
	historyMaxSynced       = 4096
)

type historyParams = history.Params
type historyPage = history.Page
type conversationHistoryStore interface {
	ConversationHistory(context.Context, string, string) (*managerstore.ConversationHistory, error)
	history.Store
	ConversationItem(context.Context, string, string, string, string) (*conversationlog.Item, error)
	PutConversationSummary(context.Context, string, string, string, int64, string) error
}

type historySynced struct {
	rev          int64
	updatedAt    time.Time
	lastTextHash uint64
}

type historyResume struct {
	after   int
	syncGen uint64
}

type conversationHistoryBook struct {
	mu                      sync.Mutex
	wake                    chan struct{}
	changes, checked        map[historyKey]uint64
	probed                  map[historyKey]time.Time
	probedGen               map[historyKey]uint64
	syncGen                 map[string]uint64
	resume                  map[historyKey]historyResume
	synced                  map[historyKey]historySynced
	syncedEvictAt           time.Time
	observeReq, observeDone map[historyKey]uint64
	retry                   map[historyKey]history.Retry
	clock                   func() time.Time
}

func (s *Service) historyNow() time.Time {
	if s.history.clock != nil {
		return s.history.clock()
	}
	return time.Now()
}

func historyQuietInterval(k historyKey) time.Duration {
	h := fnv.New64a()
	_, _ = h.Write([]byte(k.machine))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(k.session))
	return historyQuietProbe + time.Duration(h.Sum64()%uint64(historyQuietJitter))
}

func historyTextHash(rev int64, archived bool, lastText string) uint64 {
	if rev > 0 || archived || lastText == "" {
		return 0
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(lastText))
	return h.Sum64()
}

func (s *Service) historyForgetSynced(k historyKey) {
	s.history.mu.Lock()
	delete(s.history.synced, k)
	s.history.mu.Unlock()
}

func (s *Service) historyMachineReconnected(machine string) {
	aliases := s.physicalAliases(machine)
	s.history.mu.Lock()
	if s.history.syncGen == nil {
		s.history.syncGen = map[string]uint64{}
	}
	for _, alias := range aliases {
		s.history.syncGen[alias]++
	}
	for k, r := range s.history.retry {
		if !r.Deleted && slices.Contains(aliases, k.machine) {
			delete(s.history.retry, k)
		}
	}
	for k := range s.history.resume {
		if slices.Contains(aliases, k.machine) {
			delete(s.history.resume, k)
		}
	}
	s.history.mu.Unlock()
}

func (s *Service) historySegmentChanged(machine, session string) {
	if machine == "" || session == "" {
		return
	}
	aliases := s.physicalAliases(machine)
	s.history.mu.Lock()
	if s.history.observeReq == nil {
		s.history.observeReq = map[historyKey]uint64{}
	}
	for _, alias := range aliases {
		k := historyKey{alias, session}
		if s.history.retry[k].Deleted {
			continue
		}
		s.history.observeReq[k]++
		delete(s.history.synced, k)
		delete(s.history.probed, k)
		delete(s.history.probedGen, k)
		delete(s.history.resume, k)
		delete(s.history.retry, k)
	}
	s.history.mu.Unlock()
	s.historyWake()
}

func (s *Service) markHistoryObservePending(k historyKey) uint64 {
	s.history.mu.Lock()
	defer s.history.mu.Unlock()
	if s.history.observeReq == nil {
		s.history.observeReq = map[historyKey]uint64{}
	}
	s.history.observeReq[k]++
	delete(s.history.synced, k)
	return s.history.observeReq[k]
}

func (s *Service) observeLogicalHistory(ctx context.Context, k historyKey, obsReq uint64, machine, sid, historyGen string, rev int64, invalidate bool) error {
	logical, ok := s.store().(logicalConversationStore)
	if !ok {
		return nil
	}
	if err := logical.ObserveConversationSource(ctx, machine, sid, historyGen); err != nil {
		s.markHistoryObserveFailed(k)
		return err
	}
	if err := logical.ObserveConversationRevision(ctx, machine, sid, rev); err != nil {
		s.markHistoryObserveFailed(k)
		return err
	}
	s.history.mu.Lock()
	if s.history.observeReq[k] == obsReq {
		delete(s.history.observeReq, k)
		delete(s.history.observeDone, k)
	} else if obsReq > s.history.observeDone[k] {
		if s.history.observeDone == nil {
			s.history.observeDone = map[historyKey]uint64{}
		}
		s.history.observeDone[k] = obsReq
	}
	s.history.mu.Unlock()
	if invalidate {
		s.logicalChanged()
	}
	return nil
}

func (s *Service) markHistoryObserveFailed(k historyKey) {
	s.history.mu.Lock()
	if s.history.observeReq == nil {
		s.history.observeReq = map[historyKey]uint64{}
	}
	if s.history.observeReq[k] == s.history.observeDone[k] {
		s.history.observeReq[k]++
	}
	delete(s.history.synced, k)
	s.history.mu.Unlock()
}

func (s *Service) recordHistorySynced(k historyKey, change, syncGen uint64, probedAt time.Time, c proto.Session, complete bool) {
	s.history.mu.Lock()
	defer s.history.mu.Unlock()
	if s.history.syncGen[k.machine] != syncGen {
		// A reconnect occurred while this sync was in flight; do not overwrite the invalidation.
		return
	}
	if s.history.checked == nil {
		s.history.checked = map[historyKey]uint64{}
	}
	if s.history.probed == nil {
		s.history.probed = map[historyKey]time.Time{}
	}
	if s.history.probedGen == nil {
		s.history.probedGen = map[historyKey]uint64{}
	}
	s.history.checked[k] = change
	if !probedAt.IsZero() {
		s.history.probed[k] = probedAt
		s.history.probedGen[k] = syncGen
	}
	observed := s.history.observeReq[k] == s.history.observeDone[k]
	if complete && observed && !c.IsDeleted() {
		s.admitHistorySyncedLocked(k, s.historyNow(), historySynced{
			rev:          c.Rev,
			updatedAt:    c.UpdatedAt,
			lastTextHash: historyTextHash(c.Rev, c.Archived, c.LastText),
		})
	} else {
		delete(s.history.synced, k)
	}
	delete(s.history.resume, k)
	delete(s.history.retry, k)
}

func (s *Service) admitHistorySyncedLocked(k historyKey, now time.Time, entry historySynced) {
	if s.history.synced == nil {
		s.history.synced = map[historyKey]historySynced{}
	}
	if _, exists := s.history.synced[k]; exists || len(s.history.synced) < historyMaxSynced {
		s.history.synced[k] = entry
		return
	}
	// Never evict probed/probedGen timestamps and never FIFO-thrash fresh entries at
	// capacity: reclaim only expired entries (throttled) and leave overflow rows to
	// the DB fast path (zero RPCs while probed remains fresh).
	if now.Sub(s.history.syncedEvictAt) >= time.Minute {
		s.history.syncedEvictAt = now
		maxAge := historyQuietProbe + historyQuietJitter
		for ek := range s.history.synced {
			if at := s.history.probed[ek]; at.IsZero() || now.Sub(at) >= maxAge {
				delete(s.history.synced, ek)
			}
		}
	}
	if len(s.history.synced) < historyMaxSynced {
		s.history.synced[k] = entry
	}
}

func (s *Service) pruneHistoryMachine(machine string, seen map[historyKey]bool) {
	aliases := s.physicalAliases(machine)
	s.history.mu.Lock()
	for k := range s.history.synced {
		if slices.Contains(aliases, k.machine) && !seen[k] {
			delete(s.history.synced, k)
		}
	}
	for k := range s.history.probed {
		if slices.Contains(aliases, k.machine) && !seen[k] {
			delete(s.history.probed, k)
			delete(s.history.probedGen, k)
		}
	}
	for k := range s.history.probedGen {
		if slices.Contains(aliases, k.machine) && !seen[k] {
			delete(s.history.probedGen, k)
		}
	}
	for k := range s.history.observeReq {
		if slices.Contains(aliases, k.machine) && !seen[k] {
			delete(s.history.observeReq, k)
			delete(s.history.observeDone, k)
		}
	}
	for k := range s.history.observeDone {
		if slices.Contains(aliases, k.machine) && !seen[k] {
			delete(s.history.observeDone, k)
		}
	}
	for k := range s.history.checked {
		if slices.Contains(aliases, k.machine) && !seen[k] && s.history.changes[k] == s.history.checked[k] {
			delete(s.history.changes, k)
			delete(s.history.checked, k)
		}
	}
	for k := range s.history.resume {
		if slices.Contains(aliases, k.machine) && !seen[k] {
			delete(s.history.resume, k)
		}
	}
	for k, r := range s.history.retry {
		if !r.Deleted && slices.Contains(aliases, k.machine) && !seen[k] {
			delete(s.history.retry, k)
		}
	}
	s.history.mu.Unlock()
}

func historySessionActive(c proto.Session, now time.Time) bool {
	if c.Archived {
		return false
	}
	if c.Starting || c.Status == proto.StatusWorking || c.Status == proto.StatusBlocked || c.BackgroundWorking || len(c.Background) > 0 {
		return true
	}
	if c.Status == proto.StatusOffline {
		return false
	}
	return !c.UpdatedAt.IsZero() && now.Sub(c.UpdatedAt) < historyActiveWindow
}

func (s *Service) historyDB(ctx context.Context) conversationHistoryStore {
	st := s.store()
	if st == nil {
		return nil
	}
	if ctx.Value(logicalSourceKey{}) != nil {
		durable, _ := st.(conversationHistoryStore)
		return durable
	}
	var setting struct {
		Enabled *bool `json:"enabled"`
	}
	_, err := st.Setting(ctx, conversationHistoryKey, &setting)
	if err != nil || (setting.Enabled != nil && !*setting.Enabled) {
		return nil
	}
	durable, _ := st.(conversationHistoryStore)
	return durable
}

func (s *Service) historySource(ctx context.Context, machine, method string, params, out any) error {
	return s.transcriptHistory.Read(ctx, machine, method, params, out)
}

func (s *Service) historySession(ctx context.Context, machine, sid string) (proto.Session, bool) {
	if s.devs != nil {
		if c, ok := s.physicalDevices().Session(machine, sid); ok {
			if m, exists := s.fleetMachine(machine); exists {
				c.Assistant = m.isAssistant(c)
			}
			return c, true
		}
	}
	return s.session(ctx, machine, sid)
}

// historyEligible never enrolls a coding Agent merely because its launcher also runs assistants.
func (s *Service) historyEligible(ctx context.Context, machine, sid string) bool {
	if sid == "" || s.conversationAvailable(ctx, machine, sid) != nil {
		return false
	}
	if c, ok := s.historySession(ctx, machine, sid); ok {
		return c.Assistant && c.PaneID == ""
	}
	cfg := s.settings(ctx)
	return sid == cfg.Main && machine == cfg.mainRouteMachine()
}

func (s *Service) receipts(machine, session string) history.Receipts {
	return history.Receipts{Store: storeOf[history.ReceiptStore](s)(), Machine: machine, Session: session}
}

// publicHistory is shared by the bus and manager callers after logical routing.
func (s *Service) publicHistory(ctx context.Context, machine, method string, raw json.RawMessage, out any) (bool, error) {
	if !history.IsReadMethod(method) {
		return false, nil
	}
	var p historyParams
	if json.Unmarshal(raw, &p) != nil || p.SessionID == "" || p.UserInputs {
		return false, nil
	}
	value, handled, err := s.historyCall(ctx, machine, method, raw, p)
	if err != nil {
		return true, err
	}
	receipts := s.receipts(machine, p.SessionID)
	if !handled {
		if receipts.Store == nil || method != DeviceSessionItems && method != "session.item" {
			return false, nil
		}
		_, external := ctx.Value(logicalTransportKey{}).(devicewire.NodeCall)
		return true, s.transcriptHistory.ReadPublic(ctx, history.PhysicalRead{Machine: machine, Method: method, Params: raw, UseConfiguredDevices: external}, receipts, out)
	}
	switch v := value.(type) {
	case historyPage:
		v.ApplyPresentation(p)
		receipts.Attach(ctx, v.Items)
		value = v
	case proto.Item:
		value = receipts.Item(ctx, v)
	}
	return true, history.Deliver(value, out)
}

// asksForRows: ctx serves a request from outside for a conversation's rows. It may be shown what is stored where the
// source knows nothing. The manager's own reads decide by what they find, and are told that there is nothing to find.
func asksForRows(ctx context.Context) bool {
	call, external := ctx.Value(logicalTransportKey{}).(devicewire.NodeCall)
	return external && call.Method == DeviceSessionItems
}

// historyCall returns source records. The public reader owns presentation,
// including any folding or aging across a logical segment boundary.
func (s *Service) historyCall(ctx context.Context, machine, method string, raw json.RawMessage, p historyParams) (result any, handled bool, err error) {
	if p.Strict || p.UserInputs {
		return nil, false, nil
	}
	st := s.historyDB(ctx)
	if st == nil {
		return nil, false, nil
	}
	defer func() {
		if handled && err == nil {
			if gone := s.conversationAvailable(ctx, machine, p.SessionID); gone != nil {
				result, err = nil, gone
			}
		}
	}()
	if err := s.conversationAvailable(ctx, machine, p.SessionID); err != nil {
		return nil, true, err
	}
	h, err := st.ConversationHistory(ctx, machine, p.SessionID)
	if err != nil {
		s.logf("assistant: read durable history: %v", err)
		return nil, false, nil
	}
	if h == nil && !s.historyEligible(ctx, machine, p.SessionID) {
		return nil, false, nil
	}
	if method == "session.item" || method == "session.image" {
		if h == nil {
			return nil, false, nil
		}
		if c, known := s.historySession(ctx, machine, p.SessionID); known && (c.Rev == 0 || c.Rev != h.Revision || s.historyDirty(historyKey{machine, p.SessionID})) {
			return nil, false, nil
		}
		row, err := st.ConversationItem(ctx, machine, p.SessionID, h.History, p.ItemID)
		if err != nil || row == nil || !row.Complete {
			return nil, false, nil
		}
		if method == "session.image" {
			if row.Item.Image == nil || row.Item.Image.Data == "" {
				return nil, false, nil
			}
			return *row.Item.Image, true, nil
		}
		return history.ProjectReply(row.Item), true, nil
	}
	if method == DeviceAssistantHandoff {
		if h != nil {
			fresh := true
			if c, known := s.historySession(ctx, machine, p.SessionID); known {
				fresh = s.historyMatches(h, c.Rev)
			}
			if fresh {
				if out, ok := history.ProjectHandoff(ctx, st, h, false); ok {
					return mainHandoff{Summary: out.Summary, Partial: out.Partial, Recent: out.Recent}, true, nil
				}
			}
			var native json.RawMessage
			if sourceErr := s.historySource(ctx, machine, method, raw, &native); sourceErr == nil {
				return native, true, nil
			}
			if ctx.Err() != nil {
				return nil, true, ctx.Err()
			}
			if out, ok := history.ProjectHandoff(ctx, st, h, true); ok {
				out.Partial = out.Partial || !fresh || s.historyMachineOffline(ctx, machine)
				return mainHandoff{Summary: out.Summary, Partial: out.Partial, Recent: out.Recent}, true, nil
			}
		}
		return nil, false, nil
	}
	// Known current revision gives the latest end; an offline node may still have a
	// durable end, but cannot prove it has not appended since then.
	fresh := true
	if h != nil {
		offline := s.historyMachineOffline(ctx, machine)
		if c, ok := s.historySession(ctx, machine, p.SessionID); ok {
			fresh = s.historyMatches(h, c.Rev)
		}
		if h.TailSeq != nil {
			if out, ok := history.ProjectPage(ctx, st, h, p, fresh || offline, offline); ok {
				out.Partial = out.Partial || offline
				return out, true, nil
			}
		}
	}
	sourceRevision := int64(0)
	if c, known := s.historySession(ctx, machine, p.SessionID); known {
		sourceRevision = c.Rev
	}
	var source historyPage
	err = s.transcriptHistory.ReadSourcePage(ctx, machine, raw, &source)
	if err != nil && ctx.Err() != nil {
		return nil, true, ctx.Err()
	}
	var bare bool
	if err == nil {
		var bareErr error
		bare, bareErr = s.transcriptHistory.BareSource(ctx, machine, p, source, h)
		if bareErr != nil {
			err = bareErr
		}
	}
	if bare && !asksForRows(ctx) {
		return nil, true, logicalRefusal(ctx, "missing_generation")
	}
	if h != nil && (err != nil || bare) {
		if out, ok := history.ProjectPage(ctx, st, h, p, true, true); ok {
			out.Partial = true
			return out, true, nil
		}
	}
	if err != nil {
		return nil, true, err
	}
	if bare {
		source.Partial = true
		return source, true, nil
	}
	k := historyKey{machine, p.SessionID}
	var onStored func()
	if _, ok := s.store().(logicalConversationStore); ok {
		s.markHistoryObservePending(k)
		onStored = func() {
			s.markHistoryObservePending(k)
			s.historyWake()
		}
	} else {
		s.historyForgetSynced(k)
	}
	s.transcriptHistory.RememberSoon(ctx, st, machine, p.SessionID, h, p, source, sourceRevision, func(err error) {
		s.logf("assistant: persist history page: %v", err)
	}, onStored)
	// The asynchronous writer owns the original source slice.
	source.Items = slices.Clone(source.Items)
	return source, true, nil
}

func (s *Service) historyMachineOffline(ctx context.Context, machine string) bool {
	for _, d := range s.devices(ctx) {
		if d.ID == machine {
			return !d.Online && !d.Reachable
		}
	}
	return false
}

func intValue(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

func (s *Service) historyKnown(ctx context.Context, machine, sid string) bool {
	st := s.historyDB(ctx)
	if st == nil {
		return false
	}
	h, err := st.ConversationHistory(ctx, machine, sid)
	return err == nil && h != nil
}

func (s *Service) historyWake() {
	s.history.mu.Lock()
	if s.history.wake == nil {
		s.history.wake = make(chan struct{}, 1)
	}
	wake := s.history.wake
	s.history.mu.Unlock()
	select {
	case wake <- struct{}{}:
	default:
	}
}

func (s *Service) historyMatches(h *conversationlog.ConversationHistory, revision int64) bool {
	return revision > 0 && h.Revision == revision && !s.historyDirty(historyKey{h.MachineID, h.SessionID})
}

func (s *Service) historyDirty(k historyKey) bool {
	s.history.mu.Lock()
	defer s.history.mu.Unlock()
	return s.history.changes[k] != s.history.checked[k]
}

// Notifications are hints, never source records: an old event may cause a pull
// but cannot put an old generation back into the database.
func (s *Service) historySignal(machine string, sessions ...string) {
	keys := make([]historyKey, 0, len(sessions))
	for _, alias := range s.physicalAliases(machine) {
		for _, session := range sessions {
			keys = append(keys, historyKey{alias, session})
		}
	}

	s.history.mu.Lock()
	if s.history.changes == nil {
		s.history.changes = map[historyKey]uint64{}
	}
	for _, k := range keys {
		if !s.history.retry[k].Deleted {
			s.history.changes[k]++
		}
	}
	s.history.mu.Unlock()
	s.historyWake()
}

// historyLoop does bounded revision-driven pulls, without a session subscription
// or a connected UI. It also catches up after manager/node reconnects and rollback.
func (s *Service) historyLoop(ctx context.Context) {
	if _, ok := s.store().(conversationHistoryStore); !ok {
		return
	}
	s.historyWake()
	s.history.mu.Lock()
	wake := s.history.wake
	s.history.mu.Unlock()
	for {
		s.logicalSweep(ctx)
		if st := s.historyDB(ctx); st != nil {
			s.historySweep(ctx, st)
		} else if st, ok := s.store().(conversationHistoryStore); ok {
			rows, _, err := s.logicalIndex()
			if err == nil && len(rows) > 0 {
				syncCtx := context.WithValue(context.WithValue(ctx, logicalSourceKey{}, true), logicalHistoryOnlyKey{}, true)
				s.historySweep(syncCtx, st)
			}
		}
		timer := time.NewTimer(5 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-wake:
			timer.Stop()
		case <-timer.C:
		}
		// Multiple revisions in one burst share a pull, and source reads stay bounded.
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (s *Service) historySweep(ctx context.Context, st conversationHistoryStore) {
	var logicalByKey map[[2]string]*managerstore.LogicalConversation
	var logicalGen uint64
	_, hasLogical := s.store().(logicalConversationStore)
	loadLogical := func() error {
		if !hasLogical {
			return nil
		}
		logicalGen = s.logical.cache.Generation()
		var err error
		_, logicalByKey, err = s.logicalIndex()
		return err
	}
	if err := loadLogical(); err != nil {
		return
	}
	for _, machine := range s.devices(ctx) {
		if !machine.Online && !machine.Reachable {
			continue
		}
		var list []proto.Session
		if physical := s.physicalDevices(); physical != nil {
			var known bool
			list, known = physical.Sessions(machine.ID)
			if !known {
				continue
			}
			if m, ok := s.fleetMachine(machine.ID); ok {
				for i := range list {
					list[i].Assistant = m.isAssistant(list[i])
				}
			}
		} else if rows, err := s.sessions(ctx, machine.ID); err == nil {
			list = rows
		} else {
			continue
		}
		seen := make(map[historyKey]bool)
		for _, c := range list {
			if ctx.Err() != nil {
				return
			}
			if !c.Assistant || c.PaneID != "" || c.IsDeleted() {
				continue
			}
			if hasLogical && s.logical.cache.Generation() != logicalGen {
				if err := loadLogical(); err != nil {
					return
				}
			}
			source := machine.ID
			var root *managerstore.LogicalConversation
			if logicalByKey != nil {
				var lookupErr error
				root, lookupErr = s.physicalLogicalIndex(logicalByKey, source, c.SessionID)
				if lookupErr != nil {
					continue
				}
			}
			if ctx.Value(logicalHistoryOnlyKey{}) != nil && root == nil {
				continue
			}
			if root != nil {
				// Retired sources remain readable for frozen history, but their tails do
				// not revise the logical generation. Keep their original durable keys.
				matches := 0
				for _, seg := range root.Segments {
					if seg.SessionID == c.SessionID && s.physicalSameMachine(seg.MachineID, source) {
						source = seg.MachineID
						matches++
					}
				}
				if matches != 1 {
					continue
				}
			}
			seen[historyKey{source, c.SessionID}] = true
			if err := s.historySync(ctx, st, source, c); err != nil && ctx.Err() == nil {
				k := historyKey{source, c.SessionID}
				if errors.Is(err, managerstore.ErrConversationHistoryChanged) {
					s.historyForgetSynced(k)
					continue
				}
				s.history.mu.Lock()
				if s.history.retry == nil {
					s.history.retry = map[historyKey]history.Retry{}
				}
				code, _ := relayErrCode(err)
				if code == "conversation_deleted" {
					delete(s.history.changes, k)
					delete(s.history.checked, k)
					delete(s.history.probed, k)
					delete(s.history.probedGen, k)
					delete(s.history.resume, k)
					delete(s.history.synced, k)
					delete(s.history.observeReq, k)
					delete(s.history.observeDone, k)
					s.history.retry[k] = history.Retry{Deleted: true}
				} else {
					s.history.retry[k] = history.Retry{Until: s.historyNow().Add(time.Minute), Revision: c.Rev, Change: s.history.changes[k]}
				}
				s.history.mu.Unlock()
				if code != "conversation_deleted" && !errors.Is(err, history.ErrGenerationUnavailable) {
					s.logf("assistant: synchronize durable conversation: %v", err)
				}
			}
		}
		if ctx.Err() == nil && ctx.Value(logicalHistoryOnlyKey{}) == nil {
			s.pruneHistoryMachine(machine.ID, seen)
		}
	}
}

func (s *Service) historySync(ctx context.Context, st conversationHistoryStore, machine string, c proto.Session) error {
	now := s.historyNow()
	k := historyKey{machine, c.SessionID}
	s.history.mu.Lock()
	syncGen := s.history.syncGen[machine]
	change := s.history.changes[k]
	moved := change != s.history.checked[k]
	probedAt := s.history.probed[k]
	probedGen := s.history.probedGen[k]
	resume, hasResume := s.history.resume[k]
	synced, hasSynced := s.history.synced[k]
	obsReq := s.history.observeReq[k]
	obsDone := s.history.observeDone[k]
	retry := s.history.retry[k]
	s.history.mu.Unlock()
	if retry.Blocks(now, c.Rev, change) {
		return nil
	}
	if err := s.conversationAvailable(ctx, machine, c.SessionID); err != nil {
		return err
	}
	reconnected := probedGen != syncGen
	observePending := obsReq != obsDone
	probeInterval := historyQuietInterval(k)
	if historySessionActive(c, now) {
		probeInterval = historyActiveProbe
	}
	dueProbe := probedAt.IsZero() || reconnected || now.Sub(probedAt) >= probeInterval
	zeroRevMoved := c.Rev == 0 && hasSynced && (!synced.updatedAt.Equal(c.UpdatedAt) || synced.lastTextHash != historyTextHash(c.Rev, c.Archived, c.LastText))
	force := moved || dueProbe || zeroRevMoved
	if !force && !observePending && hasSynced && synced.rev == c.Rev {
		return nil
	}
	fullRescan := c.Rev == 0 && (reconnected || zeroRevMoved)
	read := 0 // the last line this sync read
	for i := range 8 {
		if s.historyDB(ctx) == nil {
			return nil
		}
		if i > 0 {
			if err := s.conversationAvailable(ctx, machine, c.SessionID); err != nil {
				return err
			}
		}
		h, err := st.ConversationHistory(ctx, machine, c.SessionID)
		if err != nil {
			return err
		}
		revision := c.Rev
		if !force && h != nil && revision > 0 && h.Revision == revision && h.TailSeq != nil &&
			conversationlog.Covers(h.Coverage, 0, *h.TailSeq) && h.SummaryKnown {
			if observePending {
				if err := s.observeLogicalHistory(ctx, k, obsReq, machine, c.SessionID, h.History, c.Rev, true); err != nil {
					return err
				}
			}
			s.recordHistorySynced(k, change, syncGen, probedAt, c, true)
			return nil
		}
		after := 0
		if h != nil {
			for _, r := range h.Coverage {
				if r.From == 0 {
					after = r.Through
					break
				}
			}
		}
		// A row of the last exchange changes after it was stored (a tool's result, a corrected line): a transcript that
		// moved is read again from there, not only after its stored end. On a rev=0 reconnect or metadata change,
		// re-read from seq 0 (continuing from a yielded multi-sweep cursor for the same syncGen) so a same-sequence
		// edit is never masked by after_seq=tail.
		if i == 0 && after > 0 {
			if fullRescan {
				if hasResume && resume.syncGen == syncGen && resume.after > 0 && resume.after <= after {
					after = resume.after
				} else {
					after = 0
				}
			} else if moved || h.Revision != c.Rev {
				if after, err = history.ExchangeStart(ctx, st, h, after); err != nil {
					return err
				}
			}
		} else if i > 0 && read < after {
			after = read
		}
		var page historyPage
		p := historyParams{SessionID: c.SessionID, After: &after, LazyImages: true}
		cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err = s.historySource(cctx, machine, DeviceSessionItems, map[string]any{"session_id": c.SessionID, "after_seq": after, "limit": 500, "lazy_images": true}, &page)
		cancel()
		if err != nil {
			return err
		}
		if h != nil && page.History != "" && page.History != h.History && after != 0 {
			after = 0
			p.After = &after
			cctx, cancel = context.WithTimeout(ctx, 15*time.Second)
			err = s.historySource(cctx, machine, DeviceSessionItems, map[string]any{"session_id": c.SessionID, "after_seq": 0, "limit": 500, "lazy_images": true}, &page)
			cancel()
			if err != nil {
				return err
			}
		}
		bare, bareErr := s.transcriptHistory.BareSource(ctx, machine, p, page, h)
		if bareErr != nil {
			return bareErr
		}
		if bare {
			return history.ErrBareSource
		}
		unchanged := h != nil && !page.Partial && !page.MoreAfter && len(page.Items) == 0 &&
			page.History != "" && page.History == h.History &&
			h.Revision == revision && h.TailSeq != nil &&
			intValue(page.ToSeq) == *h.TailSeq &&
			conversationlog.Covers(h.Coverage, 0, *h.TailSeq)
		if !unchanged {
			if err := s.transcriptHistory.Remember(ctx, st, machine, c.SessionID, h, p, page, revision); err != nil {
				return err
			}
			if _, ok := s.store().(logicalConversationStore); ok {
				obsReq = s.markHistoryObservePending(k)
				observePending = true
			}
		}
		if !unchanged || probedAt.IsZero() || observePending {
			if err := s.observeLogicalHistory(ctx, k, obsReq, machine, c.SessionID, page.History, c.Rev, !unchanged || observePending); err != nil {
				return err
			}
			observePending = false
		}
		advanced := intValue(page.ToSeq)
		for _, it := range page.Items {
			advanced = max(advanced, it.Seq)
		}
		if page.MoreAfter && advanced <= after {
			return errors.New("runtime history cursor did not advance")
		}
		read = advanced
		if !page.MoreAfter {
			fresh := h
			if !unchanged {
				fresh, err = st.ConversationHistory(ctx, machine, c.SessionID)
				if err != nil || fresh == nil {
					return err
				}
			}
			summaryKnown := fresh.SummaryKnown
			needSummary := !summaryKnown
			for _, it := range page.Items {
				needSummary = needSummary || it.Compact != nil
			}
			if needSummary {
				var handoff mainHandoff
				cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
				err := s.historySource(cctx, machine, DeviceAssistantHandoff, map[string]any{"session_id": c.SessionID}, &handoff)
				cancel()
				if err != nil {
					s.historyForgetSynced(k)
					return fmt.Errorf("read conversation summary: %w", err)
				}
				// The summary is read through a separate runtime method. Fence a
				// rewrite between the page and summary reads before checkpointing it.
				var verified historyPage
				cctx, cancel = context.WithTimeout(ctx, 10*time.Second)
				verifyErr := s.historySource(cctx, machine, DeviceSessionItems, map[string]any{"session_id": c.SessionID, "after_seq": intValue(fresh.TailSeq), "limit": 1, "lazy_images": true}, &verified)
				cancel()
				if verifyErr != nil {
					return verifyErr
				}
				if verified.History != fresh.History {
					return managerstore.ErrConversationHistoryChanged
				}
				if err := st.PutConversationSummary(ctx, machine, c.SessionID, fresh.History, fresh.Revision, clip(handoff.Summary, 12000)); err != nil {
					return err
				}
				summaryKnown = true
			}
			complete := fresh.TailSeq != nil && conversationlog.Covers(fresh.Coverage, 0, *fresh.TailSeq) && summaryKnown
			s.recordHistorySynced(k, change, syncGen, s.historyNow(), c, complete)
			return nil
		}
	}
	if fullRescan && read > 0 {
		s.history.mu.Lock()
		if s.history.syncGen[machine] == syncGen {
			if s.history.resume == nil {
				s.history.resume = map[historyKey]historyResume{}
			}
			s.history.resume[k] = historyResume{after: read, syncGen: syncGen}
		}
		s.history.mu.Unlock()
	}
	s.historyWake() // more legacy pages remain; continue in the next bounded sweep
	return nil
}
