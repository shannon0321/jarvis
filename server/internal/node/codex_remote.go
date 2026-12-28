package node

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantskills"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver/external"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

var errCodexNoOwner = errors.New("没有可共享的 app-server 运行入口")

func codexDeliveryErrors() external.DeliveryErrors {
	return external.DeliveryErrors{Refuse: refusal, Uncertain: uncertain}
}

func codexWriterConflict(err error) error { return codexDeliveryErrors().WriterConflict(err) }

type remoteThread struct {
	id, publicID, cwd, path, parent          string
	title                                    codex.ThreadTitle
	joined, releasedDesktop                  bool
	turn, status, model, effort, serviceTier string
	serviceTierRevision, revision            uint64
	external.Observation
}

type remoteAsk struct {
	cancel              context.CancelFunc
	thread, interaction string
}

type codexRemote struct {
	n            *Node
	spec         proto.CodexServer
	generation   string
	wire         *appserver.Wire
	socket       *appserver.Socket
	ctx          context.Context
	cancel       context.CancelFunc
	done         chan struct{}
	once         sync.Once
	delivery     sync.Mutex
	refreshMu    sync.Mutex
	mu           sync.Mutex
	threads      map[string]remoteThread
	asks         map[string]*remoteAsk
	joins        typingLocks
	finished     map[string]bool
	ready        bool
	verifiedHome bool
	// models: the efforts each model takes, from model/list (codex_effort.go); nil until read.
	models    map[string]codex.ModelEfforts
	inventory external.LoadedInventory
	// Tests can replace the per-read and full refresh timeouts.
	readWait, refreshWait time.Duration
}

func (n *Node) ensureCodexRemote(ctx context.Context, spec proto.CodexServer) {
	r := n.codices
	r.mu.Lock()
	old := r.remotes[spec.ID]
	if old != nil && old.spec == spec {
		r.mu.Unlock()
		return
	}
	r.mu.Unlock()
	now, print := time.Now(), external.EndpointFingerprint(spec.Endpoint) // a few lstats, outside the lock
	r.mu.Lock()
	old = r.remotes[spec.ID]
	if r.blocks(spec.Home) || old != nil && old.spec == spec || old == nil && !r.retries.Due(spec, now, print) { // codex_backoff.go
		r.mu.Unlock()
		return
	}
	r.retries.Attempted(spec, now, print)
	cctx, cancel := context.WithCancel(ctx)
	c := &codexRemote{n: n, spec: spec, generation: identity.NewUUID(), ctx: cctx, cancel: cancel, done: make(chan struct{}), threads: map[string]remoteThread{}, asks: map[string]*remoteAsk{}, finished: map[string]bool{}}
	r.remotes[spec.ID] = c
	r.mu.Unlock()
	if old != nil {
		old.close()
	}
	go c.run()
}

func (c *codexRemote) run() {
	reached := false // the handshake went through: the endpoint's backoff ends (codex_backoff.go)
	defer func() {
		c.close()
		c.n.codices.mu.Lock()
		if c.n.codices.remotes[c.spec.ID] == c {
			delete(c.n.codices.remotes, c.spec.ID)
			c.n.codices.retries.Ended(c.spec, reached)
		}
		c.n.codices.mu.Unlock()
	}()
	socket, err := c.n.codexClient().Dial(c.ctx, c.spec.Endpoint)
	if err != nil {
		return
	}
	c.mu.Lock()
	c.socket = socket
	c.mu.Unlock()
	wire := socket.Bind(c.done, c.message)
	c.mu.Lock()
	c.wire = wire
	c.mu.Unlock()
	go func() {
		socket.Read(c.ctx, wire.Receive)
		c.close()
	}()
	ctx, cancel := context.WithTimeout(c.ctx, 15*time.Second)
	verifiedHome, err := external.Initialize(ctx, wire, c.n.Version, c.n.home, c.spec.Home)
	cancel()
	if err != nil {
		return
	}
	c.mu.Lock()
	c.verifiedHome = verifiedHome
	c.mu.Unlock()
	if err = c.refresh(); err != nil {
		return
	}
	c.mu.Lock()
	c.ready = true
	c.mu.Unlock()
	reached = true
	c.n.notifyCodex()
	go c.loadModels()
	c.n.codexClient().Watch(c.ctx, 5*time.Second, func() {
		cfg := c.n.codexInventory()
		for id, instance := range cfg.Joined {
			if instance == c.spec.ID {
				if _, _, err := c.n.codexOwner(id); err == nil {
					_ = c.join(c.ctx, id, false)
				}
			}
		}
	}, c.refresh)
}

func (c *codexRemote) close() {
	c.once.Do(func() {
		c.delivery.Lock()
		defer c.delivery.Unlock()
		c.cancel()
		c.mu.Lock()
		c.ready = false
		socket := c.socket
		wire := c.wire
		for _, a := range c.asks {
			a.cancel()
		}
		ids := make([]string, 0, len(c.threads))
		for _, t := range c.threads {
			ids = append(ids, t.publicID)
		}
		c.mu.Unlock()
		if wire != nil {
			wire.Stop()
		}
		close(c.done)
		if socket != nil {
			socket.CloseNow()
		}
		for _, id := range ids {
			c.n.emitDelta(id, "")
		}
		c.n.notifyCodex()
	})
}

type remoteThreadData = appserver.Thread

func (c *codexRemote) refresh() error {
	c.refreshMu.Lock()
	defer c.refreshMu.Unlock()
	c.mu.Lock()
	wait, budget := cmp.Or(c.readWait, external.ReadWait), cmp.Or(c.refreshWait, external.RefreshWait)
	localDesktop := c.verifiedHome && c.spec.Endpoint == codexDesktopResumeEndpoint(c.spec.Home)
	c.mu.Unlock()
	var remembered map[string]string
	if localDesktop {
		remembered = c.n.codexInventory().Joined
	}
	ctx, cancel := context.WithTimeout(c.ctx, budget)
	defer cancel()
	ids, err := c.wire.LoadedThreads(ctx)
	if err != nil {
		return err
	}
	c.mu.Lock()
	plan := c.inventory.Plan(ids, time.Now(), func(raw string) string { return c.threads[raw].status })
	known := make(map[string]remoteThread, len(plan.Loaded))
	for _, raw := range plan.Loaded {
		known[raw] = c.threads[raw]
	}
	c.mu.Unlock()
	snapshot := c.inventory.Read(ctx, c.wire, codexClock{}, plan, wait)
	next := make(map[string]remoteThread, len(snapshot.Threads)+len(snapshot.Retained))
	for _, raw := range snapshot.Retained {
		if t := known[raw]; t.id != "" {
			next[raw] = t
		}
	}
	for _, d := range snapshot.Threads {
		raw := d.ID
		t := known[raw]
		path := rolloutPath(c.spec.Home, raw)
		public := c.n.registerCodex(c.spec.Home, raw, path)
		description := external.DescribeLoaded(d, t.turn, t.Ended)
		t.id, t.publicID, t.title, t.cwd = raw, public, description.Title, d.Cwd
		t.path = d.Path
		// A node restart loses the observed writer, but reattaching to the same
		// private local server's already-loaded Desktop thread needs no new claim.
		if !t.releasedDesktop && remembered[public] == c.spec.ID {
			t.releasedDesktop = codexDesktopContinuationChat(codexSource{home: c.spec.Home, thread: raw, path: path}, nil)
		}
		if d.Model != "" { // an app-server that reports a thread's settings (older ones do not: keep what join said)
			t.model, t.effort = d.Model, d.Effort
		}
		t.parent = description.Parent
		if t.parent != "" && validID(t.parent) {
			// Keep the raw thread ID: decorateCodexSession maps ancestry to public IDs once.
			c.n.registerCodex(c.spec.Home, t.parent, "")
		}
		if t.Files == nil {
			t.Files = map[string][]string{}
		}
		t.status, t.turn = description.Status, description.Turn
		if !description.Active {
			t.Observation.ClearPartial()
		}
		next[raw] = t
	}
	if snapshot.Failed > 0 || snapshot.Cut > 0 {
		c.n.logf("codex %s: thread/read failed for %d of %d threads (%d timed out, %d not read in time, %d waiting after a timeout, %d ephemeral skipped): %v", c.spec.ID, snapshot.Failed, snapshot.Reads, snapshot.TimedOut, snapshot.Cut, snapshot.Waiting, snapshot.Ephemeral, cmp.Or(snapshot.FirstError, ctx.Err()))
	}
	c.mu.Lock()
	// Preserve events that arrived during metadata RPCs; metadata never overwrites a joined thread's current turn.
	for raw, t := range next {
		if old, ok := c.threads[raw]; ok && old.revision != known[raw].revision {
			t.joined = old.joined
			t.releasedDesktop = t.releasedDesktop || old.releasedDesktop
			t.Observation.KeepNewer(old.Observation)
			t.turn, t.status, t.revision = old.turn, old.status, old.revision
			t.model, t.effort = old.model, old.effort
			t.serviceTier, t.serviceTierRevision = old.serviceTier, old.serviceTierRevision
			t.path = old.path
			next[raw] = t
		}
	}
	for _, a := range c.asks {
		if _, ok := next[a.thread]; !ok {
			a.cancel()
		}
	}
	var gone []remoteThread
	for raw, t := range c.threads {
		if _, ok := next[raw]; !ok {
			gone = append(gone, t)
		}
	}
	c.threads = next
	c.mu.Unlock()
	for _, t := range gone { // no longer loaded: an effort still waiting for its next turn is not for a later one
		c.n.dropCodexPending(t.publicID, c.generation, t.id)
	}
	return nil
}

func (n *Node) codexOwner(id string) (*codexRemote, remoteThread, error) {
	if n.codexBlocked(id) {
		return nil, remoteThread{}, errors.New("会话 ID 与另一来源重复，不能判断操作目标")
	}
	src, known := n.codexSource(id)
	if !known {
		return nil, remoteThread{}, errCodexNoOwner
	}
	n.codices.mu.Lock()
	var remotes []*codexRemote
	for _, c := range n.codices.remotes {
		remotes = append(remotes, c)
	}
	n.codices.mu.Unlock()
	var owner *codexRemote
	var thread remoteThread
	for _, c := range remotes {
		if c.spec.Home != src.home {
			continue
		}
		c.mu.Lock()
		t, ok := c.threads[src.thread]
		ready := c.ready
		c.mu.Unlock()
		if !ready || !ok {
			continue
		}
		if owner != nil {
			return nil, remoteThread{}, errors.New("仅查看：多个 app-server 声称运行这个会话，不能确定发送目标")
		}
		owner, thread = c, t
	}
	if owner == nil {
		return nil, remoteThread{}, errCodexNoOwner
	}
	return owner, thread, nil
}

func (c *codexRemote) join(ctx context.Context, id string, remember bool) error {
	defer c.joins.lock(id)()
	owner, t, err := c.n.codexOwner(id)
	if err != nil || owner != c {
		return refusal("codex_read_only", "无法确定原 app-server，未接入", nil)
	}
	if t.parent != "" {
		return refusal("codex_read_only", "这个子 Agent 由父 Agent 驱动", nil)
	}
	if t.joined {
		return nil
	}
	client := c.turns()
	if err := client.CheckLoaded(ctx, c.wire, t.id); err != nil {
		return err
	}
	c.mu.Lock()
	joining := c.threads[t.id]
	joining.joined = true
	joining.revision++
	c.threads[t.id] = joining
	c.mu.Unlock()
	reply, err := client.Attach(ctx, t.id)
	if err != nil {
		c.mu.Lock()
		joining = c.threads[t.id]
		joining.joined = false
		joining.revision++
		c.threads[t.id] = joining
		for key, ask := range c.asks {
			if ask.thread == t.id {
				delete(c.asks, key)
				ask.cancel()
			}
		}
		c.mu.Unlock()
		return err
	}
	c.mu.Lock()
	current, ok := c.threads[t.id]
	if ok {
		current.joined = true
		if reply.ServiceTier != "" && current.serviceTier == "" {
			current.serviceTier = reply.ServiceTier
			current.serviceTierRevision++
		}
		current.revision++
		current.path = cmp.Or(reply.Thread.Path, current.path)
		if reply.Model != "" {
			current.model, current.effort = reply.Model, reply.Effort
		}
		current.turn = reply.RunningTurn(current.turn, current.Ended)
		c.threads[t.id] = current
	}
	c.mu.Unlock()
	if remember && ok {
		c.rememberJoin(id)
	}
	c.n.notifyCodex()
	return nil
}

func (c *codexRemote) rememberJoin(id string) {
	c.n.codices.mu.Lock()
	c.n.codices.config.Joined[id] = c.spec.ID
	c.n.codices.mu.Unlock()
	c.n.rememberCodex()
}

func (n *Node) attachCodex(ctx context.Context, id string) error {
	defer n.typing.lock(id)()
	c, _, err := n.codexOwner(id)
	if err != nil {
		return refusal("codex_read_only", err.Error(), nil)
	}
	return c.join(ctx, id, true)
}

func (n *Node) sendCodex(ctx context.Context, id, text string, images []proto.Image) error {
	selected, err := n.sessionSelectedSkills(ctx, id, text)
	if err != nil {
		return err
	}
	c, t, err := n.codexOwner(id)
	if errors.Is(err, errCodexNoOwner) {
		if src, ok := n.codexSource(id); ok && codexDesktopChat(src) {
			return n.sendCodexDesktop(ctx, src, text, images)
		}
	}
	if err != nil {
		return refusal("codex_read_only", firstNonEmpty(err.Error(), "仅查看"), nil)
	}
	if err = c.join(ctx, id, true); err != nil {
		if conflict := codexWriterConflict(err); conflict != nil {
			return conflict
		}
		return refusal("codex_read_only", err.Error(), nil)
	}
	if codexCompactCommand(text, images) { // Codex's own command, not words for the model (codex_remote_compact.go)
		return n.compactCodex(ctx, id)
	}
	if len(selected) > 0 {
		selected, err = n.sessionSelectedSkills(ctx, id, text)
		if err != nil {
			return err
		}
	}
	paths, err := n.saveImages(images)
	if err != nil {
		return refusal("bad_image", err.Error(), nil)
	}
	input := external.Input{Text: text, Images: paths}
	for _, skill := range selected {
		input.Skills = append(input.Skills, external.Skill{Name: skill.Name, Path: skill.Path})
	}
	previous, releasedDesktop := c, t.releasedDesktop
	c, t, err = n.codexOwner(id)
	if err != nil {
		return refusal("codex_read_only", err.Error(), nil)
	}
	if len(selected) > 0 && c != previous {
		return skillSelectionError(assistantskills.ErrReference)
	}
	if releasedDesktop {
		// An old writable row must not send to an app-server that unloaded this
		// thread or route it to another owner. Only the native loaded writer
		// receives this turn.
		if c != previous || !t.joined {
			return takeoverRefusal("writer_busy")
		}
		loaded, err := c.wire.LoadedThreads(ctx)
		if err != nil || !slices.Contains(loaded, t.id) {
			return takeoverRefusal("writer_busy")
		}
	}
	pick, explicit := ctx.Value(agentSendModelPickKey{}).(*agentSendModelPick)
	receipt, err := c.turns().Send(ctx, t.nativeTurn(), input, explicit, c.activeTurn, func() (external.Settings, error) {
		model, effort := n.codexPendingTurn(id, c, t)
		var clearEffort bool
		var err error
		if explicit {
			model = cmp.Or(pick.model, model)
			effort, clearEffort, err = n.codexSettingValues(id, c, t, model, pick.effort)
		}
		return external.Settings{Model: model, Effort: effort, ClearEffort: clearEffort}, err
	})
	settings := receipt.Settings
	hasSettings := settings.Model != "" || settings.Effort != ""
	if receipt.NativeRefusal && hasSettings {
		n.dropCodexPending(id, c.generation, t.id)
	}
	if err != nil || !receipt.StartAttempted {
		return err
	}
	if hasSettings {
		n.codexTurnSettingsTaken(id, c, t.id, settings.Model, settings.Effort)
		if settings.ClearEffort {
			c.noteThreadSettings(t.id, "", "", true)
		}
	}
	if receipt.TurnID != "" {
		c.mu.Lock()
		t = c.threads[t.id]
		t.turn = receipt.TurnID
		t.status = proto.StatusWorking
		t.revision++
		c.threads[t.id] = t
		c.mu.Unlock()
	}
	n.notifyCodex()
	return nil
}

func (c *codexRemote) turns() external.Turns { return external.New(c.wire, codexDeliveryErrors()) }

func (t remoteThread) nativeTurn() external.Thread {
	return external.Thread{ID: t.id, Turn: t.turn, Status: t.status, Parent: t.parent}
}

// activeTurn reads the thread's running turn once (it began before this connection joined, so no turn/started told
// it), and keeps it; "" when none runs or it cannot be read.
func (c *codexRemote) activeTurn(ctx context.Context, thread string) string {
	turn := c.turns().ReadActiveTurn(ctx, thread)
	if turn != "" {
		c.mu.Lock()
		if t, ok := c.threads[thread]; ok && turn == t.Ended {
			turn = "" // the read is older than its end
		} else if ok && t.turn == "" {
			t.turn = turn
			t.revision++
			c.threads[thread] = t
		}
		c.mu.Unlock()
	}
	return turn
}

func (n *Node) interruptCodex(ctx context.Context, id string) error {
	defer n.typing.lock(id)()
	c, t, err := n.codexOwner(id)
	if errors.Is(err, errCodexNoOwner) {
		if src, ok := n.codexSource(id); ok && codexDesktopChat(src) {
			return n.interruptCodexDesktop(ctx, src)
		}
	}
	if err != nil {
		return refusal("codex_read_only", err.Error(), nil)
	}
	return c.turns().Interrupt(ctx, t.nativeTurn(), c.activeTurn)
}

// interruptCodexActiveTurn interrupts a running app-server turn without acquiring n.typing.lock, for callers like
// quitAgent that already hold it; returns true when turn/interrupt was sent (#12389).
func (n *Node) interruptCodexActiveTurn(ctx context.Context, id string) bool {
	c, t, err := n.codexOwner(id)
	if err != nil || t.id == "" || t.parent != "" {
		return false
	}
	ictx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if c.turns().Interrupt(ictx, t.nativeTurn(), c.activeTurn) != nil {
		return false
	}
	for deadline := time.Now().Add(500 * time.Millisecond); time.Now().Before(deadline) && ctx.Err() == nil; {
		c.mu.Lock()
		idle := t.turn == ""
		c.mu.Unlock()
		if idle {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	return true
}

func (c *codexRemote) message(m codexMessage) {
	if len(m.ID) > 0 {
		c.request(m)
		return
	}
	c.delivery.Lock()
	defer c.delivery.Unlock()
	c.mu.Lock()
	ready := c.ready
	c.mu.Unlock()
	if !ready {
		return
	}
	ev, ok := appserver.DecodeEvent(m.Method, m.Params)
	if !ok || ev.Kind == appserver.SafetyBufferingUpdated {
		return
	}
	if ev.Kind == appserver.RequestResolved {
		c.mu.Lock()
		c.finished[appserver.RequestKey(ev.RequestID)] = true
		a := c.asks[appserver.RequestKey(ev.RequestID)]
		if a != nil && a.thread == ev.ThreadID {
			delete(c.asks, appserver.RequestKey(ev.RequestID))
		}
		c.mu.Unlock()
		if a != nil && a.thread == ev.ThreadID {
			if c.n.peer != nil {
				_ = c.n.peer.Notify("interaction.dismiss", map[string]any{"id": a.interaction})
			}
			a.cancel()
		}
		return
	}
	c.mu.Lock()
	t, ok := c.threads[ev.ThreadID]
	if !ok {
		c.mu.Unlock()
		return
	}
	if ev.Kind == appserver.ThreadReverted {
		invalidateCodexPaginated(c.spec.Home)
	}
	view := external.ThreadView{Turn: t.turn, Status: t.status, Model: t.model, Effort: t.effort,
		ServiceTier: t.serviceTier, ServiceTierRevision: t.serviceTierRevision}
	effects := t.Observation.Observe(ev, time.Now(), &view)
	t.turn, t.status, t.model, t.effort = view.Turn, view.Status, view.Model, view.Effort
	t.serviceTier, t.serviceTierRevision = view.ServiceTier, view.ServiceTierRevision
	t.revision++

	c.threads[ev.ThreadID] = t
	c.mu.Unlock()
	if c.n.lifecycle != nil && (m.Method == "turn/started" || m.Method == "turn/completed") {
		if err := c.n.lifecycle.CodexTurn(t.publicID, ev.Turn.ID, m.Method, ev.Turn.Status); err != nil {
			c.n.logger.Printf("lifecycle Codex turn: %v", err)
		}
	}
	if effects.Refresh {
		go func() {
			if ev.Kind == appserver.ThreadReverted {
				_ = c.refresh()
			}
			if f, err := c.n.file(t.publicID); err == nil {
				c.n.refresh(t.publicID, f)
			}
		}()
	}
	if effects.Emit {
		c.n.emitDelta(t.publicID, effects.Delta)
	}
	if effects.Publish {
		c.n.notifyCodex()
	}
}
