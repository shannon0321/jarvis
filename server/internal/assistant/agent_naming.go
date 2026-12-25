package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agentnaming"
	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistant/autosupervise"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const agentNamingKey = "agent.naming.v1"

type agentNameRecord = agentnaming.Record

type agentNamingBook struct {
	mu        sync.Mutex
	loaded    bool
	records   map[string]agentNameRecord
	display   map[[2]string]agentNameRecord
	pending   map[string][]proto.Session
	running   bool
	scanAfter time.Time
	interval  time.Duration // zero is the production pass interval; tests use a shorter queue delay
	timer     *time.Timer
	timerSeq  uint64
	runs      sync.WaitGroup // active repair passes; database-backed test fixtures wait before closing their store
}

// errAgentNameLedger: the names could not be read, and a write over an unread ledger would drop every other name.
var errAgentNameLedger = i18n.Err("assistant-profile.agent_names_unavailable")

func agentNameKey(machine, session string) string { return agentnaming.Key(machine, session) }
func badAgentSessionName(c proto.Session) bool    { return agentnaming.BadSessionName(c) }
func (s *Service) agentNamesLocked(ctx context.Context) bool {
	b := &s.agentNames
	if b.loaded {
		return true
	}
	m := map[string]agentNameRecord{}
	if st := s.store(); st != nil {
		if _, err := st.Setting(ctx, agentNamingKey, &m); err != nil {
			s.logf("agent naming: read ledger: %v", err)
			return false
		}
	}
	if m == nil {
		m = map[string]agentNameRecord{}
	}
	b.records, b.loaded = m, true
	b.display = make(map[[2]string]agentNameRecord, len(m))
	for _, rec := range m {
		b.display[[2]string{rec.Machine, rec.Session}] = rec
	}
	return true
}

// Publish memory only after durable storage accepts the new ledger.
func (s *Service) putAgentNameLocked(ctx context.Context, key string, rec agentNameRecord) error {
	b := &s.agentNames
	next := make(map[string]agentNameRecord, len(b.records)+1)
	for k, v := range b.records {
		next[k] = v
	}
	next[key] = rec
	if st := s.store(); st != nil {
		if err := st.PutSetting(ctx, agentNamingKey, next); err != nil {
			return err
		}
	}
	b.records = next
	b.display[[2]string{rec.Machine, rec.Session}] = rec
	return nil
}

// agentNamesChanged coalesces session-list updates to repair legacy supervisor titles without model calls.
func (s *Service) agentNamesChanged(d DeviceSessions) {
	b := &s.agentNames
	b.mu.Lock()
	if s.runCtx().Err() != nil {
		b.mu.Unlock()
		return
	}
	if b.pending == nil {
		b.pending = map[string][]proto.Session{}
	}
	if d.MachineID != "" {
		b.pending[d.MachineID] = d.Sessions
	}
	if b.running {
		b.mu.Unlock()
		return
	}
	if time.Now().Before(b.scanAfter) {
		s.armAgentNamesLocked()
		b.mu.Unlock()
		return
	}
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
		b.timerSeq++
	}
	b.running = true
	pending := b.pending
	b.pending = map[string][]proto.Session{}
	interval := b.interval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	b.scanAfter = time.Now().Add(interval)
	b.runs.Add(1)
	b.mu.Unlock()
	go func() {
		defer b.runs.Done()
		defer func() {
			b.mu.Lock()
			b.running = false
			s.armAgentNamesLocked()
			b.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(s.runCtx(), 30*time.Second)
		defer cancel()
		for machine, list := range pending {
			for _, row := range list {
				if !s.sessionDeleted(ctx, machine, row.SessionID) && s.repairSupervisorTitle(ctx, machine, row) {
					s.publishSessions(machine)
				}
			}
		}
	}()
}

// b.mu is held. A generation retires an already-firing timer when a newer list starts the pass.
func (s *Service) armAgentNamesLocked() {
	b := &s.agentNames
	if b.timer != nil || len(b.pending) == 0 || s.runCtx().Err() != nil {
		return
	}
	b.timerSeq++
	generation := b.timerSeq
	b.timer = time.AfterFunc(max(time.Until(b.scanAfter), 0), func() {
		b.mu.Lock()
		if generation != b.timerSeq {
			b.mu.Unlock()
			return
		}
		b.timer = nil
		b.mu.Unlock()
		s.agentNamesChanged(DeviceSessions{})
	})
}

// agentDisplay is the manager's name for the row ("" for none) and whether it stands over a custom title.
func (s *Service) agentDisplay(machine string, c proto.Session) (title string, requested bool) {
	if c.Assistant {
		return "", false
	}
	b := &s.agentNames
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.agentNamesLocked(context.Background()) {
		return "", false
	}
	r := b.display[[2]string{machine, c.SessionID}]
	return agentnaming.Display(r, c)
}

// putInitialAgentTitle records what an Agent is called from its start: the title it was given, else one made of what it was
// given to do, which stands until its CLI has a title.
func (s *Service) putInitialAgentTitle(ctx context.Context, machine, id, title string, given bool) error {
	b := &s.agentNames
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.agentNamesLocked(ctx) {
		return errAgentNameLedger
	}
	key := agentNameKey(machine, id)
	r := b.records[key]
	r.Machine, r.Session = machine, id
	if given {
		r.InitialTitle = title
	} else {
		r.DerivedTitle = title
	}
	return s.putAgentNameLocked(ctx, key, r)
}

// nameStartedPeer records what the Agent that started a peer called it, as a dispatch records a worker's title
// (nameStartedAgent): the peer's own CLI knows it by its first message.
func (s *Service) nameStartedPeer(ctx context.Context, machine, session string) {
	name, given := s.agents.StartedName(ctx, agents.Ref{Machine: machine, Session: session})
	if !given {
		name = agentnaming.Name(name)
	}
	if name == "" {
		return
	}
	if err := s.putInitialAgentTitle(ctx, machine, session, name, given); err != nil {
		s.logf("dispatch: save peer title for %q/%q: %v", machine, session, err)
		return
	}
	s.publishSessions(machine)
}

// ownAgentTitle is what the Agent of row is called by itself, whatever to-do it is on; "" for one nothing named.
func (s *Service) ownAgentTitle(machine string, row proto.Session) string {
	title, _ := s.agentDisplay(machine, row)
	return cmp.Or(title, agentnaming.Name(row.Title))
}

// memberTitle is what a list of t's members calls the Agent of session: its name, else its folder.
func memberTitle(t Todo, session string) string {
	if i := slices.IndexFunc(t.Agents, func(a TodoAgent) bool { return a.SessionID == session }); i >= 0 {
		return cmp.Or(agentnaming.Name(t.Agents[i].Title), path.Base(t.Agents[i].Cwd))
	}
	return ""
}

// nameAgentRow puts the manager's name on a row the apps get. Native CLI/runtime session titles pass through
// untouched unless overridden by a manual rename, supervisor title, or dispatched task collaboration title.
func (s *Service) nameAgentRow(lang i18n.Lang, machine string, c *proto.Session) {
	title, requested := s.agentDisplay(machine, *c)
	if !c.Assistant && !c.TitleManual && c.TitleSource != proto.TitleSourceManual && !requested {
		todoRead := s.todos.Read()
		if todo := todoRead.AssignedItem([2]string{machine, c.SessionID}); todo != nil {
			member := slices.IndexFunc(todo.Agents, func(a TodoAgent) bool { return a.MachineID == machine && a.SessionID == c.SessionID })
			if member >= 0 && todo.Agents[member].Source == "spawned" {
				own := todo.Agents[member]
				ordinal := 1
				for _, a := range todo.Agents {
					if a.Source == "spawned" && cmp.Or(a.LinkedAt.Compare(own.LinkedAt), strings.Compare(a.MachineID, machine), strings.Compare(a.SessionID, c.SessionID)) < 0 {
						ordinal++
					}
				}
				native := c.Title
				if badAgentSessionName(*c) {
					native = ""
				}
				title = agentnaming.CollaborationTitle(lang, ordinal, todo.Title, c.Cwd, title, own.Title, native)
			} else if title == "" && badAgentSessionName(*c) {
				title = todo.Title
			}
		}
		todoRead.Close()
	}
	if title == "" {
		return
	}
	c.Title = title
	if requested || c.Agent == "agy" && !c.TitleManual {
		c.TitleSource, c.TitleManual = proto.TitleSourceAuto, false
	}
}

// Manual intent is recorded before contacting the node so the prior displayed name is preserved on failure.
func (s *Service) renameAgent(ctx context.Context, p RenameParams, c proto.Session) (json.RawMessage, error) {
	title, _ := p.Params["title"].(string)
	tab, _ := p.Params["tab_name"].(string)
	manualTitle := strings.TrimSpace(title) != ""
	manualTab := strings.TrimSpace(tab) != "" && c.HerdrTabName() != ""
	key := agentNameKey(p.MachineID, p.SessionID)
	b := &s.agentNames
	if manualTitle || manualTab {
		b.mu.Lock()
		if !s.agentNamesLocked(ctx) {
			b.mu.Unlock()
			return nil, i18n.Err("assistant-profile.agent_names_unavailable")
		}
		r := b.records[key]
		r.Machine, r.Session = p.MachineID, p.SessionID
		if manualTitle {
			r.Manual, r.Requested = true, false
		}
		r.ManualTab = r.ManualTab || manualTab
		if err := s.putAgentNameLocked(ctx, key, r); err != nil {
			b.mu.Unlock()
			return nil, err
		}
		b.mu.Unlock()
	}
	params := p.Params
	params["session_id"] = p.SessionID
	out := json.RawMessage(`{"ok":true}`)
	if params["title"] != nil || params["tab_name"] != nil {
		if err := s.call(ctx, p.MachineID, DeviceSessionRename, params, &out); err != nil {
			return nil, err
		}
	}
	if manualTitle {
		b.mu.Lock()
		r := b.records[key]
		r.Title = title
		r.RawTitle = c.Title
		r.Manual, r.Requested = true, false
		err := s.putAgentNameLocked(ctx, key, r)
		b.mu.Unlock()
		if err != nil {
			return nil, err
		}
		s.publishSessions(p.MachineID)
	}
	return out, nil
}

func (s *Service) supervisorSessionTitle(ctx context.Context, title string) string {
	return i18n.T(s.lang(ctx), "assistant-profile.supervisor_session_title", i18n.Args{"title": oneLine(title)})
}

func (s *Service) putSupervisorTitle(ctx context.Context, machine, session, title string) error {
	b := &s.agentNames
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.agentNamesLocked(ctx) {
		return errAgentNameLedger
	}
	key := agentNameKey(machine, session)
	r := b.records[key]
	if r.Manual || r.ManualTab {
		return nil
	}
	r.Machine, r.Session, r.SupervisorTitle = machine, session, title
	return s.putAgentNameLocked(ctx, key, r)
}

func (s *Service) repairSupervisorTitle(ctx context.Context, machine string, row proto.Session) bool {
	b := &s.agentNames
	key := agentNameKey(machine, row.SessionID)
	b.mu.Lock()
	eligible := s.agentNamesLocked(ctx) && agentnaming.EligibleSupervisorRepair(row, b.records[key])
	b.mu.Unlock()
	if !eligible {
		return false
	}
	root, lead, active := s.leaderTask(ctx, machine, row.SessionID)
	if !active || root.DoneAt != nil || root.Supervision == nil ||
		root.Supervision.SupervisorSource != autosupervise.Auto ||
		root.Supervision.Supervisor != leaderRef(lead.MachineID, lead.SessionID) {
		return false
	}
	title := s.supervisorSessionTitle(ctx, root.Title)
	b.mu.Lock()
	defer b.mu.Unlock()
	r := b.records[key]
	if !agentnaming.EligibleSupervisorRepair(row, r) {
		return false
	}
	r.Title, r.SupervisorTitle = title, title
	if err := s.putAgentNameLocked(ctx, key, r); err != nil {
		s.logf("agent naming: supervisor title repair: %v", err)
		return false
	}
	return true
}
