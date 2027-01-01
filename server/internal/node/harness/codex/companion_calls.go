package codex

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/speed"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

type runtimeParams struct {
	OwnershipEpoch *int64               `json:"ownership_epoch"`
	Skills         []proto.RuntimeSkill `json:"selected_skills"`

	ContextBinding   *proto.LaunchBinding `json:"context_binding"`
	answer           bool                 // internal reply to an async question, never decoded from the wire
	OwnerInput       bool                 `json:"owner_input"`
	WaitForIdle      bool                 `json:"wait_for_idle"`
	SessionID        string               `json:"session_id"`
	ResumeID         string               `json:"resume_session_id"`
	Launcher         string               `json:"launcher"`
	Cwd              string               `json:"cwd"`
	Text             string               `json:"text"`
	Prompt           string               `json:"prompt"`
	Title            string               `json:"title"`
	MessageID        string               `json:"client_msg_id"`
	Images           []proto.Image        `json:"images"`
	Model            string               `json:"model"`
	Speed            string               `json:"speed"`
	ServiceTier      string               `json:"service_tier"`
	Effort           string               `json:"effort"`
	Mode             string               `json:"permission_mode"`
	ReadOnly         bool                 `json:"readonly"`
	OnlyIdle         bool                 `json:"only_idle"`
	Assistant        bool                 `json:"assistant"`
	Since            int                  `json:"since_seq"`
	After            *int                 `json:"after_seq"`
	Before           int                  `json:"before_seq"`
	From             int                  `json:"from_seq"`
	Through          int                  `json:"through_seq"`
	Turns            int                  `json:"turns"`
	VisibleExchanges bool                 `json:"visible_exchanges"`
	Limit            int                  `json:"limit"`
	LazyImages       bool                 `json:"lazy_images"`
	StrictRead       bool                 `json:"strict_read"`
	SourceRows       bool                 `json:"source_rows"`
	History          string               `json:"history"`
	ItemID           string               `json:"item_id"`
	AtItem           string               `json:"at_item_id"`
	NumTurns         int                  `json:"num_turns"`
	Occurrence       int                  `json:"occurrence"`
	PromptsAfter     *int                 `json:"prompts_after"`
	Restore          string               `json:"restore"`
	Roots            []string             `json:"roots"`
}

type nativeThread struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Preview    string          `json:"preview"`
	Cwd        string          `json:"cwd"`
	Source     json.RawMessage `json:"source"`
	ParentID   string          `json:"parent_thread_id"`
	ParentIDV2 string          `json:"parentThreadId"`
	AgentName  string          `json:"agentNickname"`
	AgentRole  string          `json:"agentRole"`
	Model      string          `json:"model"`
	Ephemeral  bool            `json:"ephemeral"`
	Status     nativeStatus    `json:"status"`
	Turns      []nativeTurn    `json:"turns"`
}

type nativeError struct {
	Message           string          `json:"message"`
	AdditionalDetails string          `json:"additionalDetails"`
	CodexErrorInfo    json.RawMessage `json:"codexErrorInfo"`
}

type nativeTurn struct {
	ID          string       `json:"id"`
	Status      string       `json:"status"`
	Items       []nativeItem `json:"items"`
	StartedAt   int64        `json:"startedAt"`
	CompletedAt int64        `json:"completedAt"`
	DurationMs  *int64       `json:"durationMs"`
	Error       nativeError  `json:"error"`
}

type threadReply struct {
	permission     string
	ServiceTier    json.RawMessage `json:"serviceTier"`
	Thread         nativeThread    `json:"thread"`
	Model          string          `json:"model"`
	Effort         string          `json:"reasoningEffort"`
	TurnsCursor    string          `json:"turnsBackwardsCursor"`
	ApprovalPolicy json.RawMessage `json:"approvalPolicy"`
	Sandbox        json.RawMessage `json:"sandbox"`
}

func (r *Runtime) request(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	var p runtimeParams
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, err
		}
	}
	if p.Speed != "" && (method != "session.start" || p.ResumeID != "" || !proto.ValidSpeed(p.Speed)) {
		return nil, &rpc.Error{Code: "invalid_request"}
	}
	if harness.GenerationMethod(method) {
		return harness.GenerationCall(r, method, raw)
	}
	if method == "session.resume" || method == "session.start" {
		if _, draining := r.Held(); draining {
			return nil, &rpc.Error{Code: "draining"} // the host starts it on the current generation
		}
	}
	if id := p.SessionID; id != "" && method != "session.start" && method != "session.resume" && harness.NativeMutation(method) {
		done, err := r.Admit(id, p.OwnershipEpoch)
		if err != nil {
			return nil, err
		}
		defer done()
	}
	switch method {
	case assistantwire.DeviceSessionPrepareTools:
		return r.bridge.PrepareManagedTools(ctx, raw)
	case "launchers.models", "launchers.check":
		return r.models(ctx, p, method == "launchers.check")
	case "launchers.skills":
		return r.skills(ctx, p)
	case "session.resume":
		p.ResumeID = cmp.Or(p.ResumeID, p.SessionID)
		if p.ResumeID == "" {
			return nil, &rpc.Error{Code: "invalid_request"}
		}
		return r.start(ctx, p, "")
	case "session.start":
		return r.start(ctx, p, "")
	}
	r.mu.Lock()
	s := r.sessions[p.SessionID]
	r.mu.Unlock()
	if s == nil {
		return nil, &rpc.Error{Code: proto.CodeNotFound}
	}
	switch method {
	case proto.MethodAckTurns:
		var ack proto.TurnAck
		if err := json.Unmarshal(raw, &ack); err != nil {
			return nil, err
		}
		r.mu.Lock()
		defer r.unlockAndSend()
		if harness.AckTurns(&s.row, ack) {
			r.keepLocked()
			r.publishChangedLocked(s.process)
		}
		return nil, nil
	case proto.MethodSessionCatalog:
		return r.catalog(ctx, s)
	case proto.MethodRuntimeInputPermission:
		r.mu.Lock()
		defer r.mu.Unlock()
		var mode string
		if s.ready && !s.row.IsSubagent && !s.row.Archived && s.row.ReadOnlyReason == "" && s.turn != "" && s.turn == s.permissionTurn {
			mode = s.activePermission
		}
		return proto.RuntimeInputPermission{Mode: mode}, nil
	case "session.items", "session.watch", "session.item", "session.image":
		if err := r.readStored(ctx, s); err != nil {
			return nil, err
		}
		return r.read(s, method, p)
	case "session.unwatch", "session.info":
		return r.read(s, method, p)
	}
	if method == "session.interrupt" || method == "session.stop" {
		return r.interrupt(s)
	}
	if method == "session.fork" && p.AtItem != "" {
		if err := r.readStored(ctx, s); err != nil {
			return nil, err
		}
	}
	if method == "session.close" && p.OnlyIdle {
		r.mu.Lock()
		app := s.process
		if app == nil && s.row.Status == proto.StatusOffline && r.sessions[p.SessionID] == s && r.starts[p.SessionID] == nil {
			r.mu.Unlock()
			return nil, nil
		}
		if !r.reserveIdleLocked(s, harness.ProcessExitedQuietly) {
			r.mu.Unlock()
			return nil, &rpc.Error{Code: "agent_busy"}
		}
		r.mu.Unlock()
		err := r.finishIdle(app)
		r.mu.Lock()
		r.keepLocked()
		r.publishLocked()
		r.unlockAndSend()
		return nil, err
	}
	if method == "session.archive" || method == "session.close" && !p.OnlyIdle {
		r.mu.Lock()
		thread := s.row.SourceThreadID
		r.mu.Unlock()
		if err := r.stopStart(ctx, p.SessionID, thread); err != nil {
			return nil, err
		}
	}
	// Select the incarnation under its operation lock. An idle retirement may
	// have won between lookup and admission, including while another send resumed it.
	sending := method == "session.send" || method == proto.MethodSessionSendUnseen
	for {
		s.op.Lock()
		r.mu.Lock()
		current := r.sessions[p.SessionID]
		resume := sending && current == s && s.row.Status == proto.StatusOffline && !s.row.Archived && !s.row.IsSubagent
		if current == s && !resume {
			if s.process != nil {
				s.process.used.Touch(r.cfg.Clock.Now())
			}
			r.mu.Unlock()
			break
		}
		r.mu.Unlock()
		s.op.Unlock()
		if resume {
			if _, err := r.start(ctx, runtimeParams{ResumeID: p.SessionID, OwnershipEpoch: p.OwnershipEpoch, Model: p.Model, Effort: p.Effort}, ""); err != nil {
				return nil, rpc.NotSent(err)
			}
			r.mu.Lock()
			current = r.sessions[p.SessionID]
			r.mu.Unlock()
			sending = false
		}
		if current == nil {
			return nil, rpc.NotSent(&rpc.Error{Code: proto.CodeNotFound})
		}
		s = current
	}
	defer s.op.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.mu.Lock()
	isSubagent, thread := s.row.IsSubagent, s.row.SourceThreadID
	r.mu.Unlock()
	if isSubagent {
		return nil, &rpc.Error{Code: "unsupported"}
	}
	app := s.process
	params := map[string]any{"threadId": thread}
	if app == nil {
		// A session State listed has not run since: what needs it running waits until a message resumes it.
		switch method {
		case "session.close":
			r.mu.Lock()
			if harness.ClearIdleStop(&s.row) {
				r.keepLocked()
				r.publishLocked()
			}
			r.unlockAndSend()
			return nil, nil
		case "session.rewind", "session.compact":
			return nil, &rpc.Error{Code: "unsupported", Data: notDelivered}
		}
	}
	switch method {
	case "session.send", proto.MethodSessionSendUnseen, proto.MethodSessionSteer:
		return r.send(ctx, s, p, method)
	case "session.speed":
		return r.setSpeed(ctx, s, p.ServiceTier)
	case "session.modes":
		return r.stageModel(s, p)
	case "session.close":
		if err := app.close(); err != nil {
			return nil, err
		}
		r.mu.Lock()
		if s.resumeOnSend {
			s.resumeOnSend = false
			r.keepLocked()
		}
		r.mu.Unlock()
		app.ended(false)
		return nil, nil
	case "session.fork":
		r.mu.Lock()
		if thread == "" || s.row.Archived {
			r.mu.Unlock()
			return nil, &rpc.Error{Code: "fork_unsupported"}
		}
		if s.turn != "" || s.row.Status == proto.StatusWorking || s.row.Status == proto.StatusBlocked {
			r.mu.Unlock()
			return nil, &rpc.Error{Code: "fork_turn_running"}
		}
		p.Launcher, p.Cwd, p.Mode = s.row.Launcher, s.row.Cwd, s.row.PermissionMode
		p.ResumeID = thread
		if p.AtItem != "" {
			p.AtItem = s.forkTurn(p.AtItem)
			if p.AtItem == "" {
				r.mu.Unlock()
				return nil, &rpc.Error{Code: "fork_mismatch"}
			}
		}
		r.mu.Unlock()
		return r.start(ctx, p, p.SessionID)
	case "session.rewind":
		return app.rewind(ctx, s, thread, p)
	case "session.compact":
		return nil, r.compact(ctx, s, thread)
	case "session.rename":
		return r.rename(ctx, s, p.Title)
	case "session.archive", "session.unarchive":
		archive := method == "session.archive"
		if err := r.withThread(ctx, s, func(app *companion) error {
			return app.wire.Call(ctx, "thread/"+strings.TrimPrefix(method, "session."), params, nil)
		}); err != nil {
			var refusal *RPCError
			if archive && errors.As(err, &refusal) && refusal.Code == -32600 &&
				strings.HasPrefix(refusal.Message, "no rollout found for thread id ") {
				return nil, &rpc.Error{Code: "invalid_session_id", Message: err.Error()}
			}
			return nil, err
		}
		r.mu.Lock()
		s.row.Archived = archive
		r.keepLocked()
		r.publishLocked()
		r.unlockAndSend()
		return nil, nil
	default:
		return nil, &rpc.Error{Code: "unsupported"}
	}
}

func (s *companionSession) forkTurn(id string) string {
	for _, item := range s.items {
		if item.ID == id && item.Role == "assistant" && item.Kind == proto.KindText && item.Facets != nil {
			return item.Facets.TurnID
		}
	}
	return ""
}

func (s *companionSession) itemTurn(id string) string {
	for _, item := range s.items {
		if item.ID == id && item.Facets != nil {
			return item.Facets.TurnID
		}
	}
	return ""
}

func (r *Runtime) start(ctx context.Context, p runtimeParams, forkOf string) (any, error) {
	key := cmp.Or(p.ResumeID, p.SessionID)
	if p.ResumeID != "" && forkOf == "" {
		r.mu.Lock()
		if old := r.resumedLocked(p.ResumeID); old != nil {
			key = old.row.SessionID
		}
		r.mu.Unlock()
	}
	if key != "" {
		if forkOf == "" {
			done, err := r.Admit(key, p.OwnershipEpoch)
			if err != nil {
				return nil, err
			}
			defer done()
		}
		var release func()
		var err error
		ctx, release, err = r.lockStart(ctx, key)
		if err != nil {
			return nil, err
		}
		defer release()
	}
	r.mu.Lock()
	if r.draining {
		r.mu.Unlock()
		return nil, &rpc.Error{Code: "draining"}
	}
	if p.ResumeID != "" && p.Launcher == "" && forkOf == "" {
		if existing := r.resumedLocked(p.ResumeID); existing != nil {
			p.Launcher = existing.row.Launcher
		}
	}
	r.mu.Unlock()
	profile, err := r.profile(p.Launcher)
	if err != nil {
		return nil, err
	}
	if p.Assistant || r.cfg.TicketIssuer == nil || r.cfg.PersonaExecutable == "" {
		return nil, &rpc.Error{Code: "unsupported"}
	}
	s := r.newSession(profile, p.Cwd)
	s.restrictedPolicy = profile.RestrictedAssetRecovery.Clone()
	s.restrictedMatcher = r.resolveRestrictedMatcher(profile.Name, s.restrictedPolicy)
	s.resumeOnSend = forkOf != ""
	if forkOf == "" {
		id := cmp.Or(p.SessionID, p.ResumeID)
		if id != "" && (!proto.ValidLifecycleSession(id) || strings.Contains(id, "@")) {
			return nil, &rpc.Error{Code: "invalid_session_id"}
		}
		if id != "" {
			s.row.SessionID, s.history = id, id
		}
	}
	if p.ReadOnly {
		p.Mode = proto.ModePlan
	} else if p.ResumeID == "" {
		p.Mode = cmp.Or(p.Mode, harnesspolicy.Codex.DefaultMode())
	}
	r.mu.Lock()
	if p.ResumeID == "" && r.sessions[s.row.SessionID] != nil {
		r.mu.Unlock()
		return nil, &rpc.Error{Code: "session_exists"}
	}
	if p.ResumeID != "" && forkOf == "" {
		for _, existing := range r.sessions {
			if existing.row.SessionID != p.ResumeID && existing.row.SourceThreadID != p.ResumeID {
				continue
			}
			if existing.row.SessionID != key {
				r.mu.Unlock()
				return nil, harness.ErrBusy
			}
			if existing.row.IsSubagent || existing.row.Archived {
				r.mu.Unlock()
				return nil, &rpc.Error{Code: "unsupported"}
			}
			if !canChangePermission(existing.row.PermissionMode, p.Mode) {
				r.mu.Unlock()
				return nil, &rpc.Error{Code: proto.CodeModesUnsupported}
			}
			if existing.row.Status == proto.StatusOffline {
				p.ContextBinding = cmp.Or(p.ContextBinding, contextpolicy.Binding(existing.row))
				s.row.SessionID = existing.row.SessionID
				s.row.Status = harness.ReopenedStatus(&existing.row)
				s.row.SetTurnReceipts(existing.row.TurnReceipts())
				s.history = existing.history
				s.revision = existing.revision
				s.watched = existing.watched
				s.deliveries = maps.Clone(existing.deliveries)
				s.resumeOnSend = existing.resumeOnSend
				p.ResumeID = existing.row.SourceThreadID
				p.Cwd = cmp.Or(p.Cwd, existing.row.Cwd)
				p.Mode = cmp.Or(p.Mode, existing.row.PermissionMode)
				p.Model, p.Effort = cmp.Or(p.Model, existing.row.Model), cmp.Or(p.Effort, existing.row.Effort)
				s.row.PendingSwitch = existing.row.PendingSwitch
				s.row.Title, s.row.TitleSource, s.row.TitleManual = existing.row.Title, existing.row.TitleSource, existing.row.TitleManual
				s.row.SetStartedAt(existing.row.StartedAt())
				break
			}
			if p.ContextBinding != nil && !contextpolicy.Equal(p.ContextBinding, contextpolicy.Binding(existing.row)) {
				r.mu.Unlock()
				return nil, contextpolicy.Refuse(contextpolicy.RequiresRebind)
			}
			if profile.Name != existing.row.Launcher ||
				p.Mode != "" && p.Mode != existing.row.PermissionMode ||
				p.Model != "" && p.Model != existing.row.Model ||
				p.Effort != "" && p.Effort != existing.row.Effort ||
				p.Prompt != "" || p.Text != "" || len(p.Images) > 0 {
				r.mu.Unlock()
				return nil, &rpc.Error{Code: "agent_busy"}
			}
			row := existing.snapshot()
			r.mu.Unlock()
			return map[string]any{"session": row}, nil
		}
		if existing := r.sessions[s.row.SessionID]; existing != nil && existing.row.SourceThreadID != p.ResumeID {
			r.mu.Unlock()
			return nil, &rpc.Error{Code: "session_exists"}
		}
	}
	s.initialPermission(p.Mode)
	r.mu.Unlock()
	ticket, err := r.cfg.TicketIssuer.Issue(ctx, s.row.SessionID)
	if err != nil {
		return nil, err
	}
	if ticket == "" {
		return nil, errors.New("app-server MCP ticket is empty")
	}
	var app *companion
	if err := harness.Launch(ctx, r.logf, r.cfg.Dialect, s.row.SessionID, profile.Name, func(ctx context.Context) (err error) {
		app, err = r.open(ctx, r.launch(profile, p.Cwd, &s.row, ticket), s)
		return err
	}); err != nil {
		return nil, err
	}
	r.notify(proto.EventStartPhase, proto.StartPhaseEvent{SessionID: s.row.SessionID, Phase: proto.StartSpawned})
	attached := false
	defer func() {
		if !attached {
			_ = app.close()
		}
	}()
	method := "thread/start"
	params := map[string]any{}
	if p.Cwd != "" {
		params["cwd"] = p.Cwd
	}
	if model := cmp.Or(p.Model, profile.Model); model != "" && (p.ResumeID == "" || p.Model != "") {
		params["model"] = model
	}
	config, err := ThreadContextConfig(p.ContextBinding, p.Effort)
	if err != nil {
		return nil, err
	}
	if len(config) != 0 {
		params["config"] = config
	}
	if p.ResumeID != "" {
		method, params["threadId"] = "thread/resume", p.ResumeID
	}
	if forkOf != "" {
		method = "thread/fork"
		params["ephemeral"], params["deferGoalContinuation"] = false, true
		if p.AtItem != "" {
			params["lastTurnId"] = p.AtItem
		}
	}
	tier := speed.Tier(p.Speed)
	if tier != "" {
		params["serviceTier"] = tier
	}
	result, err := app.openThread(ctx, method, params, p.Mode)
	if err != nil {
		return nil, err
	}
	thread := result.Thread
	if thread.ID == "" || (method == "thread/resume" && thread.ID != p.ResumeID) ||
		(forkOf != "" && (thread.ID == p.ResumeID || thread.Ephemeral)) {
		r.unhandled(s, method, "", "invalid_thread_response")
		return nil, errors.New("invalid app-server thread response")
	}
	var models map[string]ModelEfforts
	if len(result.ServiceTier) != 0 {
		listCtx, cancel := context.WithTimeout(ctx, modelcatalog.ProbeTimeout)
		models, err = ReadModels(listCtx, app.wire.Call)
		cancel()
		if err != nil && tier != "" {
			return nil, err
		}
	}
	model := cmp.Or(result.Model, thread.Model, p.Model)
	if tier != "" && (ServiceTier(result.ServiceTier) != tier || !speed.Offered(models[model].Tiers, tier)) {
		return nil, &rpc.Error{Code: "agent_speed_model", Message: i18n.T(i18n.From(ctx), "rpc-errors.assistant_service_tier_refused")}
	}
	if result.TurnsCursor != "" {
		thread.Turns, err = app.loadTurns(ctx, thread.ID)
		if err != nil {
			return nil, err
		}
	}
	if forkOf != "" && p.AtItem != "" && (len(thread.Turns) == 0 || thread.Turns[len(thread.Turns)-1].ID != p.AtItem) {
		return nil, &rpc.Error{Code: "fork_mismatch"}
	}
	contextConfig := app.contextSource.ReadThreadContext(ctx, app.wire.Call, cmp.Or(thread.Cwd, p.Cwd), config)
	history := app.lockHistory(thread.Turns)
	if err := ctx.Err(); err != nil {
		r.mu.Unlock()
		return nil, err
	}
	if p.ResumeID != "" && forkOf == "" {
		if cur := r.sessions[s.row.SessionID]; cur != nil && cur.row.Archived {
			r.mu.Unlock()
			return nil, &rpc.Error{Code: "unsupported"}
		}
	}
	if s.row.SourceThreadID = thread.ID; !s.nameLocked(thread.Name) {
		s.promptTitleLocked(cmp.Or(thread.Preview, p.Prompt, p.Text)) // a new thread's first message is the one it starts with
	}
	s.threadPermission = result.permission
	s.row.Cwd, s.row.Model, s.row.Effort = cmp.Or(thread.Cwd, p.Cwd), model, cmp.Or(result.Effort, p.Effort)
	s.models = models
	s.row.ServiceTier = ServiceTier(result.ServiceTier)
	s.refreshTiers()
	s.contextConfig = contextConfig
	contextConfig.Start(&s.row, thread.ID, p.ContextBinding)
	// Kept before anything lists it: a restart lists the session again under this id, on this thread.
	if err := r.saveLocked(s); err != nil {
		r.mu.Unlock()
		return nil, err
	}
	if s.turn == "" && thread.Status == "active" {
		for _, turn := range thread.Turns {
			if turn.Status == "inProgress" && turn.ID != s.lastTurn {
				s.startForegroundTurn(turn.ID)
				app.turnStateLocked(s, turn, true)
			}
		}
	}
	select {
	case <-app.done:
		r.goOffline(s, harness.ProcessLost)
	default:
	}
	app.used.Touch(r.cfg.Clock.Now())
	app.ephemeral = thread.Ephemeral
	app.threads[thread.ID], r.sessions[s.row.SessionID] = s, s
	unknown := app.appendHistoryLocked(s, history)
	for _, item := range s.items {
		if item.Role == "user" && item.Kind == proto.KindText {
			s.restrictedState.NoteInitialPrompt(item.Text)
			break
		}
	}
	if p.ReadOnly {
		s.threadPermission = proto.ModePlan
	}
	s.ready = true
	s.row.SetStartPhase(proto.StartToolsReady)
	attached = true
	r.notifyLocked(proto.EventStartPhase, proto.StartPhaseEvent{SessionID: s.row.SessionID, Phase: s.row.StartPhase()})
	r.publishLocked()
	row := s.snapshot()
	r.unlockAndSend()
	for _, item := range unknown {
		r.unhandled(s, method, item.Type, "unknown_or_malformed_item")
	}
	if p.Prompt != "" || p.Text != "" || len(p.Images) > 0 {
		s.op.Lock()
		_, err := r.send(ctx, s, p, "session.send")
		s.op.Unlock()
		if err != nil {
			return nil, err
		}
		r.notify(proto.EventStartPhase, proto.StartPhaseEvent{SessionID: s.row.SessionID, Phase: proto.StartFirstInput})
	}
	if forkOf != "" {
		return map[string]any{"session_id": row.SessionID, "session": row}, nil
	}
	return map[string]any{"session": row}, nil
}

type startFlight struct {
	done   chan struct{}
	cancel context.CancelFunc // non-nil while start or resume is launching
}

func (r *Runtime) lockStart(ctx context.Context, key string) (context.Context, func(), error) {
	for {
		r.mu.Lock()
		active := r.starts[key]
		if active == nil {
			if r.starts == nil {
				r.starts = make(map[string]*startFlight)
			}
			startCtx, cancel := context.WithCancel(ctx)
			fl := &startFlight{done: make(chan struct{}), cancel: cancel}
			r.starts[key] = fl
			r.mu.Unlock()
			return startCtx, func() {
				cancel()
				r.mu.Lock()
				delete(r.starts, key)
				close(fl.done)
				r.mu.Unlock()
			}, nil
		}
		done := active.done
		r.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-done:
		}
	}
}

func (r *Runtime) stopStart(ctx context.Context, id, thread string) error {
	for {
		r.mu.Lock()
		fl := r.starts[id]
		if fl == nil && thread != "" {
			fl = r.starts[thread]
		}
		if fl == nil {
			r.mu.Unlock()
			return nil
		}
		if fl.cancel != nil {
			fl.cancel()
		}
		done := fl.done
		r.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Check the applied policy before admitting any input, including on clean recovery.
func (p *companion) openThread(ctx context.Context, method string, params map[string]any, mode string) (threadReply, error) {
	if mode != "" {
		params["approvalPolicy"], params["sandbox"] = nativePolicy(mode)
	}
	var reply threadReply
	if err := p.wire.Call(ctx, method, params, &reply); err != nil {
		return reply, err
	}
	reply.permission = threadPermission(reply)
	if mode == harnesspolicy.ModeReadOnly && reply.permission != mode {
		return reply, &rpc.Error{Code: "readonly_unsupported", Message: i18n.T(i18n.From(ctx), "rpc-errors.readonly_unsupported")}
	}
	return reply, nil
}

func nativePolicy(mode string) (string, string) {
	binding, ok := harnesspolicy.Codex.Modes[mode]
	if !ok {
		binding = harnesspolicy.Codex.Modes[proto.ModeDefault]
	}
	return binding.ApprovalPolicy, binding.Sandbox
}

func (r *Runtime) send(ctx context.Context, s *companionSession, p runtimeParams, method string) (any, error) {
	inputCtx, inputRPC, err := r.beginInputRPC(ctx, s, p.MessageID)
	if err != nil {
		return nil, rpc.NotSent(err)
	}
	defer r.endInputRPC(s, inputRPC)
	r.mu.Lock()
	turn, last, archived, offline := s.turn, s.lastTurn, s.row.Archived, s.row.Status == proto.StatusOffline
	thread, appliedModel, appliedEffort, mode := s.row.SourceThreadID, s.row.Model, s.row.Effort, s.row.PermissionMode
	pick, pending := s.row.PendingSwitch, s.blockedByCard()
	launcher, pinnedPolicy := s.row.Launcher, s.restrictedPolicy
	r.mu.Unlock()
	if pinnedPolicy == nil && r.cfg.ResolveRestrictedAssetRecovery != nil {
		matcher := r.resolveRestrictedMatcher(launcher, nil)
		r.mu.Lock()
		s.restrictedMatcher = matcher
		r.mu.Unlock()
	}
	if pending && !p.OwnerInput && !p.answer {
		return nil, &rpc.Error{Code: proto.CodeInteractionPending, Data: notDelivered, Message: i18n.T(i18n.Default, "devices-held.interaction_wait")}
	}
	if p.WaitForIdle && turn != "" {
		return nil, &rpc.Error{Code: assistantwire.CodeConversationBusy, Data: notDelivered}
	}
	model, effort := p.Model, p.Effort
	if pick != nil && model == "" {
		model, effort = pick.Model, cmp.Or(effort, pick.Effort)
	}
	if effort == "" && (model == "" || model == appliedModel) {
		effort = appliedEffort
	}
	if r.engine.AppServer.TurnModel {
		model = cmp.Or(model, appliedModel)
	}
	if archived {
		return nil, &rpc.Error{Code: "unsupported", Data: notDelivered,
			Message: i18n.T(i18n.Default, "rpc-errors.companion_archived_send")}
	}
	if offline {
		return nil, &rpc.Error{Code: "unsupported", Data: notDelivered,
			Message: i18n.T(i18n.Default, "rpc-errors.companion_offline_send")}
	}
	if prior, seen := s.deliveries[p.MessageID]; p.MessageID != "" && seen {
		if prior.accepted {
			return sendAccepted(), nil
		}
		if prior.unknown && method != proto.MethodSessionSendUnseen {
			return nil, deliveryUnknown()
		}
	}
	text := cmp.Or(p.Text, p.Prompt)
	if len(p.Skills) == 0 && text == "/compact" && len(p.Images) == 0 && method != proto.MethodSessionSteer {
		return nil, r.compact(inputCtx, s, thread)
	}
	input := make([]map[string]any, 0, 1+len(p.Images)+len(p.Skills))
	for _, skill := range p.Skills {
		input = append(input, map[string]any{"type": "skill", "name": skill.Name, "path": skill.Path})
	}
	if text != "" {
		input = append(input, map[string]any{"type": "text", "text": text, "text_elements": []any{}})
	}
	for _, image := range p.Images {
		if image.Data == "" || !strings.HasPrefix(image.Mime, "image/") {
			return nil, &rpc.Error{Code: "invalid_request"}
		}
		input = append(input, map[string]any{"type": "image", "url": "data:" + image.Mime + ";base64," + image.Data})
	}
	if len(input) == 0 {
		return nil, &rpc.Error{Code: "invalid_request"}
	}
	startParams := func() map[string]any {
		params := map[string]any{"threadId": thread, "input": input}
		if r.engine.AppServer.TurnPolicy && mode != "" {
			setTurnPolicy(params, mode)
		}
		if effort != "" && effort != "auto" {
			params["effort"] = effort
		}
		if model != "" {
			params["model"] = model
		}
		if tier := speed.Tier(p.Speed); tier != "" {
			params["serviceTier"] = tier
		}
		if p.MessageID != "" {
			params["clientUserMessageId"] = p.MessageID
		}
		return params
	}
	native, params := "turn/start", map[string]any(nil)
	if turn != "" {
		native, params = "turn/steer", map[string]any{"threadId": thread, "input": input, "expectedTurnId": turn}
		if p.MessageID != "" {
			params["clientUserMessageId"] = p.MessageID
		}
	} else if method == proto.MethodSessionSteer {
		return nil, &rpc.Error{Code: "no_active_turn", Data: notDelivered}
	} else {
		params = startParams()
	}
	var response turnStartReply
	if native == "turn/start" {
		r.mu.Lock()
		s.restrictedState.RecordUserInput(text, p.Images)
		r.mu.Unlock()
		response, err = r.startTurn(ctx, inputCtx, s, inputRPC, params)
	} else {
		err = s.process.wire.Call(inputCtx, native, params, &response)
		if err == nil {
			r.mu.Lock()
			s.restrictedState.AppendUserInput(text, p.Images)
			r.mu.Unlock()
		}
	}
	if native == "turn/steer" && method != proto.MethodSessionSteer && NoActiveTurn(err) {
		// The turn ended before the steer reached it and the app-server took nothing: the message starts the next turn.
		r.mu.Lock()
		last = s.lastTurn
		s.restrictedState.RecordUserInput(text, p.Images)
		r.mu.Unlock()
		turn, native = "", "turn/start"
		response, err = r.startTurn(ctx, inputCtx, s, inputRPC, startParams())
	}
	// Only a definitive refusal for this thread permits a retry of the same input.
	if native == "turn/start" && missingThread(err, thread) {
		if recoverErr := r.resumeInputThread(inputCtx, s, thread, mode); recoverErr != nil {
			return nil, &rpc.Error{Code: "app_server_rejected", Message: recoverErr.Error(), Data: notDelivered}
		}
		response, err = r.startTurn(ctx, inputCtx, s, inputRPC, startParams())
	}
	if err != nil {
		if native == "turn/steer" && method != proto.MethodSessionSteer && TurnNotSteerable(err) {
			// Busy like any running turn: the sender keeps the message for when it ends. An explicit steer keeps its refusal.
			return nil, &rpc.Error{Code: assistantwire.CodeConversationBusy, Data: notDelivered}
		}
		var rejection *RPCError
		if errors.As(err, &rejection) {
			return nil, &rpc.Error{Code: "app_server_rejected", Message: rejection.Message, Data: notDelivered}
		}
		if p.MessageID != "" {
			r.mu.Lock()
			s.deliveries[p.MessageID] = delivery{unknown: true, until: r.cfg.Clock.Now().Add(deliveryUnknownFor)}
			r.mu.Unlock()
		}
		return nil, deliveryUnknown()
	}
	r.mu.Lock()
	if p.MessageID != "" {
		s.deliveries[p.MessageID] = delivery{accepted: true}
	}
	// A native steer takes only text and images. Keep its settings for the next turn.
	if native == "turn/steer" && (p.Model != "" || p.Effort != "") {
		s.row.PendingSwitch = nextModelPick(s.row, p.Model, p.Effort, r.cfg.Clock.Now().UTC())
		r.keepLocked()
		r.publishLocked()
	}
	if s.row.StartPhase() == proto.StartToolsReady {
		s.row.SetStartPhase(proto.StartFirstInput)
	}
	r.unlockAndSend()
	if id := response.Turn.ID; turn == "" && id != "" {
		r.mu.Lock()
		if s.row.Status != proto.StatusOffline && inputCtx.Err() == nil && !s.interrupted[id] {
			if s.turn == "" && s.lastTurn == last {
				s.startForegroundTurn(id)
				s.row.SetTurnPhase(proto.TurnPhaseSubmitting, "")
			}
			if s.turn == id {
				s.permissionTurn = id
				s.activePermission = mode
				if !r.engine.AppServer.TurnPolicy {
					s.activePermission = s.threadPermission
				}
			}
			s.applyModel(cmp.Or(response.Model, model))
			s.row.Effort = cmp.Or(response.Effort, effort)
			if pick != nil && s.row.PendingSwitch == pick {
				// This turn used or superseded the selection it saw at admission.
				s.row.PendingSwitch = nil
			}
			r.keepLocked()
			r.publishLocked()
		}
		r.unlockAndSend()
	}
	return sendAccepted(), nil
}

func sendAccepted() map[string]any {
	return map[string]any{"accepted": true, "delivered": "sent"}
}

// notDelivered marks a refusal whose input never reached the app-server, so a sender may send it again.
var notDelivered = json.RawMessage(`{"delivered":"none"}`)

// deliveryUnknown: the app-server was given the input and ended without an answer, so it may have taken it.
func deliveryUnknown() error {
	return &rpc.Error{Code: assistantwire.CodeDeliveryUnknown, Message: i18n.T(i18n.Default, "rpc-errors.companion_delivery_unknown"),
		Data: json.RawMessage(`{"delivered":"unknown"}`)}
}

func providerAgentModels(profile Profile) []proto.AgentModel {
	out := make([]proto.AgentModel, 0, len(profile.Models))
	for _, model := range profile.Models {
		if model.ID == "" || slices.ContainsFunc(out, func(row proto.AgentModel) bool { return row.ID == model.ID }) {
			continue
		}
		row := profile.Catalog.ProviderModel(model)
		row.Default = profile.Model == row.ID
		out = append(out, row)
	}
	return out
}

func mergeProfileModels(discovered []proto.AgentModel, profile Profile) []proto.AgentModel {
	declared := providerAgentModels(profile)
	if len(declared) == 0 {
		return discovered
	}
	if len(discovered) == 0 {
		if !slices.ContainsFunc(declared, func(m proto.AgentModel) bool { return m.Default }) {
			declared[0].Default = true
		}
		return declared
	}
	seen := make(map[string]bool, len(discovered))
	for _, m := range discovered {
		seen[strings.ToLower(m.ID)] = true
	}
	var missing []proto.AgentModel
	for _, m := range declared {
		if !seen[strings.ToLower(m.ID)] {
			missing = append(missing, m)
		}
	}
	if len(missing) == 0 {
		return discovered
	}
	// If the launcher's configured default model comes from declared gateway models, put declared models first.
	if profile.Model != "" && slices.ContainsFunc(missing, func(m proto.AgentModel) bool { return strings.EqualFold(m.ID, profile.Model) }) {
		for i := range discovered {
			discovered[i].Default = false
		}
		return append(missing, discovered...)
	}
	return append(discovered, missing...)
}

func fallbackProfileModels(profile Profile) []proto.AgentModel {
	rows := providerAgentModels(profile)
	if profile.CatalogHome != "" && len(rows) == 0 {
		rows = ReadHomeModels(profile.CatalogHome)
	}
	if profile.Model != "" && !slices.ContainsFunc(rows, func(row proto.AgentModel) bool { return row.ID == profile.Model }) {
		rows = append([]proto.AgentModel{{ID: profile.Model, Name: profile.Model, Default: true}}, rows...)
	} else if len(rows) != 0 && !slices.ContainsFunc(rows, func(row proto.AgentModel) bool { return row.Default }) {
		rows[0].Default = true
	}
	return profile.Catalog.Normalize(rows)
}

func (r *Runtime) models(ctx context.Context, p runtimeParams, check bool) (any, error) {
	profile, err := r.profile(p.Launcher)
	if err != nil {
		return nil, err
	}
	out := proto.LauncherModels{Agent: r.cfg.Dialect, DisplayName: profile.DisplayName, SupportsStartModel: true,
		CatalogOrder: true, SupportsStartEffort: profile.Catalog.SupportsEffort()}
	fallback := func(err error) (any, error) {
		if !check && ctx.Err() == nil {
			out.Models = fallbackProfileModels(profile)
			if len(out.Models) != 0 {
				return out, nil
			}
		}
		return nil, err
	}
	listCtx, cancel := context.WithTimeout(ctx, modelcatalog.ProbeTimeout)
	defer cancel()
	app, err := r.open(listCtx, r.launch(profile, p.Cwd, nil, ""), nil)
	if err != nil {
		return fallback(err)
	}
	defer app.close()
	pages := 20
	if check {
		pages = 1
	}
	rows, err := listModels(listCtx, app.wire.Call, false, pages)
	if err != nil {
		return fallback(err)
	}
	contextCatalog := app.contextSource.ReadThreadContext(listCtx, app.wire.Call, p.Cwd, nil)
	for _, m := range rows {
		if m.Hidden || m.ModelID() == "" {
			continue
		}
		model := m.Row()
		model.ContextCapability = contextCatalog.catalogCapability(model.ID)
		if profile.Gateway && model.ID == profile.Model {
			model = profile.Catalog.GatewayEfforts(model)
		}
		out.Models = append(out.Models, model)
	}
	if !check {
		out.Models = profile.Catalog.Normalize(mergeProfileModels(out.Models, profile))
		if len(out.Models) == 0 {
			out.Models = fallbackProfileModels(profile)
		}
	}
	if check {
		for _, model := range out.Models {
			if model.Default {
				return map[string]any{"ok": true, "model": model.ID}, nil
			}
		}
		return map[string]bool{"ok": true}, nil
	}
	return out, nil
}

// skills is what skills/list answers for a folder under a launcher (its own CODEX_HOME, configuration and profile), with
// the roots a conversation has besides, whatever else runs. No thread is opened and no model asked.
func (r *Runtime) skills(ctx context.Context, p runtimeParams) (out json.RawMessage, err error) {
	profile, err := r.profile(p.Launcher)
	if err != nil {
		return nil, err
	}
	app, err := r.open(ctx, r.launch(profile, p.Cwd, nil, ""), nil)
	if err != nil {
		return nil, err
	}
	defer app.close()
	if len(p.Roots) != 0 {
		if err := app.wire.Call(ctx, "skills/extraRoots/set", map[string]any{"extraRoots": p.Roots}, nil); err != nil {
			return nil, err
		}
	}
	return out, app.wire.Call(ctx, "skills/list", map[string]any{"cwds": []string{p.Cwd}, "forceReload": true}, &out)
}

func threadPermission(reply threadReply) string {
	var approval, sandbox string
	var policy struct {
		Type          string
		NetworkAccess bool
	}
	_ = json.Unmarshal(reply.ApprovalPolicy, &approval)
	if json.Unmarshal(reply.Sandbox, &sandbox) != nil {
		if json.Unmarshal(reply.Sandbox, &policy) != nil {
			return ""
		}
		sandbox = policy.Type
	}
	if approval == "" || sandbox == "" {
		return ""
	}
	readOnly := harnesspolicy.Codex.Modes[harnesspolicy.ModeReadOnly]
	if approval == readOnly.ApprovalPolicy && (sandbox == readOnly.Sandbox || sandbox == readOnly.TurnSandbox) {
		if policy.NetworkAccess {
			return ""
		}
		return harnesspolicy.ModeReadOnly
	}
	if sandbox == "dangerFullAccess" {
		sandbox = "danger-full-access"
	}
	return PermissionMode(approval, sandbox)
}
