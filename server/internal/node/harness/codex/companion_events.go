package codex

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assetrecovery"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

type nativeStatus string

func (s *nativeStatus) UnmarshalJSON(raw []byte) error {
	var name string
	if err := json.Unmarshal(raw, &name); err == nil {
		*s = nativeStatus(name)
		return nil
	}
	var value struct{ Type string }
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	*s = nativeStatus(value.Type)
	return nil
}

type nativeItem struct {
	ID           string   `json:"id"`
	Type         string   `json:"type"`
	Text         string   `json:"text"`
	Status       string   `json:"status"`
	Command      string   `json:"command"`
	Description  string   `json:"description"`
	ToolSummary  string   `json:"toolSummary"`
	ProcessID    string   `json:"processId"`
	ProcessIDAlt string   `json:"process_id"`
	Background   bool     `json:"background"`
	ExitCode     *int     `json:"exitCode"`
	DurationMS   *int64   `json:"durationMs"`
	Tool         string   `json:"tool"`
	Server       string   `json:"server"` // of an mcpToolCall
	Receivers    []string `json:"receiverThreadIds"`
	AgentStates  map[string]struct {
		Status  string `json:"status"`
		Message string `json:"message"`
	} `json:"agentsStates"`
	Task struct {
		ID      string `json:"id"`
		TaskID  string `json:"taskId"`
		Status  string `json:"status"`
		Summary string `json:"summary"`
		Exit    *int   `json:"exitCode"`
	} `json:"taskNotification"`
	ChildID   string          `json:"agentThreadId"`
	AgentRole string          `json:"agentRole"`
	AgentName string          `json:"agentNickname"`
	Kind      string          `json:"kind"`
	Model     string          `json:"model"`
	Raw       json.RawMessage `json:"-"`
	rows      []proto.Item
}

func (i *nativeItem) UnmarshalJSON(raw []byte) error {
	type fields nativeItem
	if err := json.Unmarshal(raw, (*fields)(i)); err != nil {
		return err
	}
	i.Raw = slices.Clone(raw)
	return nil
}

type nativeEvent struct {
	ConversationID string
	ThreadID       string `json:"threadId"`
	TurnID         string `json:"turnId"`
	ItemID         string `json:"itemId"`
	Delta          string `json:"delta"`
	SummaryIndex   int    `json:"summaryIndex"`
	ContentIndex   int    `json:"contentIndex"`
	Explanation    string `json:"explanation"`
	WarningText    string `json:"message"`
	WarningSummary string `json:"summary"`
	Goal           struct {
		Objective   string `json:"objective"`
		Status      string `json:"status"`
		TokensUsed  int    `json:"tokensUsed"`
		TokenBudget int    `json:"tokenBudget"`
		Seconds     int    `json:"timeUsedSeconds"`
	} `json:"goal"`
	ThreadName   string          `json:"threadName"`
	ProcessID    string          `json:"processId"`
	ProcessIDAlt string          `json:"process_id"`
	Handle       string          `json:"processHandle"`
	ExitCode     *int            `json:"exitCode"`
	Status       nativeStatus    `json:"status"`
	RequestID    json.RawMessage `json:"requestId"`
	Thread       nativeThread    `json:"thread"`
	Turn         nativeTurn      `json:"turn"`
	Item         nativeItem      `json:"item"`
	Plan         []struct {
		Step   string `json:"step"`
		Status string `json:"status"`
	} `json:"plan"`
	TokenUsage TokenUsageUpdate `json:"tokenUsage"`
	Error      nativeError      `json:"error"`
	WillRetry  bool             `json:"willRetry"`
	Settings   struct {
		ServiceTier     json.RawMessage `json:"serviceTier"`
		Model, Effort   string
		ReasoningEffort string `json:"reasoningEffort"`
	} `json:"threadSettings"`
}

func (p *companion) event(message Message) {
	r := p.r
	if len(message.ID) == 0 && message.Method == "account/rateLimits/updated" {
		p.reportRateLimits(message.Params)
		return
	}
	if len(message.ID) == 0 && isUnprojectedNotification(message.Method) {
		return
	}
	// A card is decoded outside the session lock before it becomes visible.
	if len(message.ID) > 0 {
		p.receiving.Add(1)
		defer p.receiving.Add(-1)
	}
	p.used.Touch(r.cfg.Clock.Now())
	var event nativeEvent
	if len(message.Params) == 0 || message.Params[0] != '{' || json.Unmarshal(message.Params, &event) != nil {
		r.mu.Lock()
		primary := p.primary
		r.mu.Unlock()
		severity := proto.NoticeSeverityInfo
		if len(message.ID) > 0 {
			severity = proto.NoticeSeverityWarning
		}
		r.unhandledWithSeverity(primary, message.Method, "", "malformed_params", severity)
		if len(message.ID) > 0 {
			p.wire.ReplyError(message.ID, -32602, "Invalid params")
		}
		return
	}
	p.historyMu.Lock()
	r.mu.Lock()
	p.historyMu.Unlock()
	if p.retired {
		r.mu.Unlock()
		return
	}
	threadID := cmp.Or(event.ThreadID, event.Thread.ID)
	if message.Method == "execCommandApproval" || message.Method == "applyPatchApproval" {
		threadID = event.ConversationID
	}
	s := p.threads[threadID]
	if s == nil {
		primary := p.primary
		if threadID != "" && p.primary != nil && p.primary.row.SourceThreadID != "" && threadID != p.primary.row.SourceThreadID &&
			message.Method != "thread/started" {
			r.mu.Unlock()
			if len(message.ID) == 0 {
				switch message.Method {
				case "thread/status/changed", "warning", MethodSafetyBufferingUpdated:
					// The app-server can announce a child before the collab item binds it to its parent.
					return
				}
			}
			severity := proto.NoticeSeverityInfo
			if len(message.ID) != 0 {
				severity = proto.NoticeSeverityWarning
			}
			r.unhandledWithSeverity(primary, message.Method, event.Item.Type, "unknown_thread", severity)
			if len(message.ID) != 0 {
				p.wire.ReplyError(message.ID, -32602, "Unknown thread")
			}
			return
		}
		s = p.primary
	}
	if len(message.ID) > 0 {
		if s != nil && s.interrupted[event.TurnID] {
			r.mu.Unlock()
			p.wire.ReplyError(message.ID, -32602, "Turn was interrupted")
			return
		}
		r.mu.Unlock()
		p.requestCard(s, message)
		return
	}
	reason, recovery, exhausted := p.notificationWithRecoveryLocked(s, message.Method, event)
	r.unlockAndSend()
	if recovery != nil {
		go r.runRestrictedAssetRecovery(recovery.ctx, s, p, recovery)
	}
	if exhausted != nil {
		r.logf("%s: session %s: restricted asset recovery retry limit reached (%d/%d); surfacing turn error",
			r.cfg.Dialect, exhausted.SessionID, exhausted.Attempt, exhausted.MaxRetries)
		// The last turn can complete before its turn/start response reaches
		// the recovery worker. Queue the terminal event behind that worker
		// without blocking the reader that has to deliver the response.
		go func() {
			s.op.Lock()
			defer s.op.Unlock()
			r.reportRestrictedAssetEvent(*exhausted)
		}()
	}
	if reason != "" {
		r.unhandled(s, message.Method, event.Item.Type, reason)
	}
}

func (p *companion) notificationWithRecoveryLocked(s *companionSession, method string, e nativeEvent) (string, *activeRecovery, *assetrecovery.Event) {
	r := p.r
	if s == nil {
		if method == MethodSafetyBufferingUpdated {
			return "", nil, nil
		}
		return "unbound_notification", nil, nil
	}
	turnID := cmp.Or(e.TurnID, e.Turn.ID)
	if s.interrupted[turnID] && method != "process/exited" {
		return "", nil, nil
	}
	if method == "turn/started" && s.interruption != nil && s.interruption.accepted != nil && turnID != "" {
		r.captureInterruptedStart(s, s.interruption, turnID)
		return "", nil, nil
	}
	// activity: the event is the conversation's own, and its time is the row's last change. Filing the thread away
	// (archived, restored, unloaded, closed) is not: stamped, the manager took the echo of its own archive for new
	// activity in the conversation and restored it at once, a live idle Codex session coming straight back.
	changed, activity := true, true
	progress := false
	switch method {
	case MethodSafetyBufferingUpdated:
		// Both edges are activity for the current turn. The app-server owns
		// buffering and resumes streaming through the ordinary item deltas.
		changed = s.turn != "" && s.turn == e.TurnID && s.row.SourceThreadID == e.ThreadID
		progress = true
	case "thread/started":
		if e.Thread.ID == "" {
			return "malformed_thread", nil, nil
		}
		if parentID := e.Thread.parentID(); parentID != "" {
			parent := p.threads[parentID]
			if parent == nil && p.primary != nil && p.primary.row.SourceThreadID == parentID {
				parent = p.primary
			}
			if parent == nil {
				return "unknown_parent_thread", nil, nil
			}
			p.childLocked(parent, e.Thread.ID, cmp.Or(e.Thread.Name, e.Thread.AgentName), e.Thread.AgentRole, e.Thread.Model, "running", "", e.TurnID)
		} else if s == p.primary && (s.row.SourceThreadID == "" || s.row.SourceThreadID == e.Thread.ID || s.rebuildingThread) {
			p.threads[e.Thread.ID] = s
			s.row.SourceThreadID = e.Thread.ID
		} else if p.threads[e.Thread.ID] == nil {
			return "unlisted_thread", nil, nil
		}
	case "thread/status/changed":
		status := s.row.Status
		switch e.Status {
		case "active":
			if s.turn == "" && (s.interruption != nil || s.lastTurn != "" && s.interrupted[s.lastTurn]) {
				return "", nil, nil
			}
			if !s.blockedByCard() {
				s.row.Status = proto.StatusWorking
			}
			p.childStatusLocked(s, "running", "", e.TurnID)
		case "idle", "notLoaded", "systemError":
			if s.turn == "" && s.recovery == nil {
				// An unloaded thread (notLoaded) was filed away, not used: no activity, and a closed one stays
				// offline. One reported idle again while it already was did nothing new either.
				unloaded, failed := e.Status == "notLoaded", e.Status == "systemError"
				settled := s.row.Status == proto.StatusIdle || s.row.Status == proto.StatusDone
				activity = !unloaded && (!settled || failed)
				if failed || !settled && (!unloaded || s.row.Status != proto.StatusOffline) {
					s.row.Status = proto.StatusIdle
				}
				if failed {
					p.childStatusLocked(s, "errored", "", e.TurnID)
				} else {
					p.childStatusLocked(s, "idle", "", e.TurnID)
				}
			}
		default:
			return "unknown_thread_status", nil, nil
		}
		progress = status == s.row.Status && !s.row.IsSubagent
	case "thread/goal/cleared":
		s.row.Goal = nil
	case "thread/goal/updated":
		s.row.Goal = &proto.GoalInfo{Objective: e.Goal.Objective, Status: e.Goal.Status, TokensUsed: e.Goal.TokensUsed,
			TokenBudget: e.Goal.TokenBudget, Seconds: e.Goal.Seconds, UpdatedAt: r.cfg.Clock.Now().UTC()}
	case "thread/name/updated":
		if s.nameLocked(e.ThreadName) {
			r.keepLocked()
		}
	case "thread/settings/updated":
		s.applyModel(e.Settings.Model)
		if tier := ServiceTier(e.Settings.ServiceTier); tier != "" {
			s.row.ServiceTier = tier
			s.tierRevision++
		}
		s.row.Effort = cmp.Or(e.Settings.ReasoningEffort, e.Settings.Effort, s.row.Effort)
	case "thread/archived", "thread/unarchived":
		s.row.Archived, activity = method == "thread/archived", false
		r.keepLocked()
	case "thread/closed", "thread/deleted":
		r.goOffline(s, harness.ProcessLost)
		r.keepLocked()
		activity = false
		p.cancelCardsLocked(s, "")
	case "thread/reverted":
		// The corresponding rollback response carries the authoritative turns.
		changed = false
	case "turn/started":
		if e.Turn.ID == "" {
			return "malformed_turn", nil, nil
		}
		if s.recovery != nil && e.Turn.ID != s.recovery.failedTurn {
			s.recovery = nil
		}
		if s.turn != e.Turn.ID {
			s.turnUsage = nil
		}
		s.restrictedState.NoteTurnStarted()
		s.contextEvents.BindIdleCompactionTurn(e.Turn.ID, s.lastTurn)
		s.startForegroundTurn(e.Turn.ID)
		s.toolsOf(e.Turn.ID)
		s.row.SetTurnPhase(proto.TurnPhaseThinking, "")
		s.row.TurnError = ""
		p.turnStateLocked(s, e.Turn, true)
		if !slices.Contains(s.turns, e.Turn.ID) {
			s.turns = append(s.turns, e.Turn.ID)
		}
		p.childStatusLocked(s, "running", "", e.Turn.ID)
	case "turn/completed":
		if e.Turn.ID == "" {
			return "malformed_turn", nil, nil
		}
		if s.turn == "" || s.turn == e.Turn.ID {
			// A completion can be redelivered after a later turn. Imported
			// turns and already closed live turns are both in the thread.
			if s.turn == "" && slices.Contains(s.turns, e.Turn.ID) || s.lastTurn == e.Turn.ID || !s.contextEvents.CompleteTurn(s.turn, e.Turn.ID) {
				return "", nil, nil
			}
			s.lastTurn = e.Turn.ID
		}
		var end proto.TerminalTurn
		if !slices.Contains(s.turns, e.Turn.ID) {
			s.turns = append(s.turns, e.Turn.ID)
		}
		var usage []proto.TokenUsage
		if s.turn == e.Turn.ID {
			usage, s.turnUsage = s.turnUsage, nil
		}
		var exhausted *assetrecovery.Event
		if s.turn == "" || s.turn == e.Turn.ID {
			s.row.TurnInterrupted = false
			origErr := cmp.Or(e.Turn.Error.Message, e.Turn.Error.AdditionalDetails)
			if origErr == "" && e.Turn.Status == "failed" {
				origErr = s.row.TurnError
				if origErr == "" {
					origErr = i18n.T(i18n.Default, "rpc-errors.companion_turn_lost")
				}
			}
			failed := e.Turn.Status != "interrupted" && (e.Turn.Status == "failed" || origErr != "")
			succeeded := !failed && e.Turn.Status != "interrupted"
			if succeeded {
				s.restrictedState.NoteTurnSucceeded()
			}
			var decision assetrecovery.Decision
			if failed && !s.row.IsSubagent && !s.row.Archived && s.restrictedMatcher != nil && s.recovery == nil {
				decision = s.restrictedState.EvaluateFailure(s.restrictedMatcher, e.Turn.Error.Message, e.Turn.Error.AdditionalDetails)
			}
			if decision.Retry {
				recCtx, recCancel := context.WithCancel(p.ctx)
				recovery := &activeRecovery{
					ctx:           recCtx,
					cancel:        recCancel,
					failedTurn:    e.Turn.ID,
					originalError: origErr,
					decision:      decision,
				}
				s.recovery = recovery
				s.turn = ""
				s.row.Status = proto.StatusWorking
				s.row.Compaction = nil
				s.row.TurnError = ""
				p.turnStateLocked(s, e.Turn, false)
				s.row.SetStartPhase("")
				s.row.SetTurnPhase(proto.TurnPhaseSubmitting, "")
				s.toolsOver()
				clear(s.deltas)
				clear(s.reasoning)
				r.deltaLocked(s, "", "")
				p.cancelCardsLocked(s, e.Turn.ID)
				r.keepLocked()
				if changed && s.ready {
					if activity {
						s.row.UpdatedAt = r.cfg.Clock.Now().UTC()
					}
					r.publishChangedLocked(p)
				}
				return "", recovery, nil
			}
			if decision.Exhausted {
				ev := assetrecovery.Event{
					SessionID:   s.row.SessionID,
					Launcher:    s.row.Launcher,
					Model:       s.row.Model,
					Effort:      s.row.Effort,
					ThreadID:    s.row.SourceThreadID,
					FailedTurn:  e.Turn.ID,
					Strategy:    assetrecovery.StrategyNone,
					Outcome:     assetrecovery.OutcomeExhausted,
					Attempt:     decision.Attempt,
					MaxRetries:  decision.MaxRetries,
					EntityCount: len(decision.Entities),
					Reason:      "max_retries_reached",
				}
				exhausted = &ev
			}
			s.turn, s.row.Status = "", r.bridge.FinishedTurn(e.Turn.Status, succeeded)
			s.row.Compaction = nil
			s.toolsOver()
			p.turnStateLocked(s, e.Turn, false)
			s.row.TurnError = origErr
			s.row.SetStartPhase("")
			s.row.SetTurnPhase("", "")
			clear(s.deltas)
			clear(s.reasoning)
			r.deltaLocked(s, "", "")
			end = r.endTurn(s, e.Turn.ID)
			status := e.Turn.Status
			if failed {
				status = "failed"
			}
			p.childStatusLocked(s, status, s.row.LastText, e.Turn.ID)
		}
		key := "duration:" + e.Turn.ID
		if _, exists := s.live[key]; !exists && (e.Turn.DurationMs != nil || len(usage) > 0) {
			at := r.cfg.Clock.Now().UTC()
			if e.Turn.CompletedAt > 0 {
				at = time.Unix(e.Turn.CompletedAt, 0).UTC()
			}
			item := proto.Item{TS: at, Role: "system", Kind: proto.KindTurnDuration,
				Usage: usage, Facets: &proto.ItemFacets{TurnID: e.Turn.ID}}
			if ms := e.Turn.DurationMs; ms != nil && *ms >= 0 {
				item.TurnDuration = &proto.TurnDuration{DurationMS: *ms, Source: "app_server", TurnID: e.Turn.ID}
			}
			p.itemLocked(s, key, item)
		}
		p.cancelCardsLocked(s, e.Turn.ID)
		if activity && changed && s.ready {
			s.row.UpdatedAt = r.cfg.Clock.Now().UTC()
		}
		r.keepLocked()
		if end.Turn > 0 {
			r.notifyLocked(proto.EventTurnEnded, end)
		}
		if changed && s.ready {
			r.publishChangedLocked(p)
		}
		return "", nil, exhausted
	case "item/started", "item/completed":
		if e.Item.Type == "contextCompaction" {
			if method == "item/started" {
				if s.turn == "" {
					s.contextEvents.BindIdleCompactionTurn(e.TurnID, s.lastTurn)
					return "", nil, nil
				}
				if s.turn != cmp.Or(e.TurnID, s.turn) {
					return "", nil, nil
				}
				s.row.Compaction = &proto.Compaction{State: proto.CompactionRunning, StartedAt: r.cfg.Clock.Now().UTC()}
			} else if !s.noteContextBoundary(e.TurnID, e.Item.ID) {
				return "", nil, nil
			}
		}
		if s.turn != "" && s.turn == e.TurnID {
			s.toolsOf(e.TurnID)
			if phase := s.itemWork(e.Item, method == "item/started", r.cfg.Clock.Now().UTC()); phase != "" {
				s.row.SetTurnPhase(phase, "")
			}
		}
		if method == "item/completed" && e.Item.Type == "agentMessage" && r.engine.AppServer.WorkerQuestions {
			p.asyncQuestionLocked(s, e.Item)
		}
		if !p.projectLocked(s, e.TurnID, e.Item, method == "item/started") {
			return "unknown_or_malformed_item", nil, nil
		}
		// Compaction edges and changes to the thread tree must reach the host in order.
		progress = e.Item.Type != "contextCompaction" && !e.Item.collaboration()
	case "item/agentMessage/delta", "item/plan/delta", "item/reasoning/summaryTextDelta",
		"item/reasoning/textDelta", "item/commandExecution/outputDelta", "item/fileChange/outputDelta":
		if e.ItemID == "" {
			return "malformed_delta", nil, nil
		}
		p.deltaLocked(s, method, e)
		changed = false
	case "turn/plan/updated":
		p.planLocked(s, e)
		progress = true
	case "thread/tokenUsage/updated":
		if s.contextEvents.Accept(s.turn, s.lastTurn, e.TurnID, e.TokenUsage.Total.Tokens) {
			s.tokenUsage(e)
			progress = true
		} else {
			changed = false
		}
	case "thread/compacted":
		if !s.noteContextBoundary(e.TurnID, "") {
			return "", nil, nil
		}
		r.upsertLocked(s, -1, proto.Item{TS: r.cfg.Clock.Now().UTC(), Role: "system", Kind: proto.KindNotice,
			Facets: &proto.ItemFacets{TurnID: e.TurnID, Notice: &proto.NoticeFacet{Code: proto.NoticeCodeCompacted}}})
	case "item/commandExecution/terminalInteraction", "process/exited", "backgroundEvent":
		id := cmp.Or(e.ProcessID, e.ProcessIDAlt, e.Handle, e.ItemID)
		if id == "" {
			return "malformed_process_event", nil, nil
		}
		if method != "backgroundEvent" && s.processIDs[id] == "" {
			// Terminal polling is not a launch. Exit notifications can arrive without a thread ID.
			if method != "process/exited" || e.ThreadID != "" {
				return "", nil, nil
			}
			for _, child := range p.threads {
				if child.processIDs[id] != "" {
					s = child
					break
				}
			}
			if s.processIDs[id] == "" {
				return "", nil, nil
			}
		}
		status := string(e.Status)
		if method == "process/exited" {
			status = "completed"
		}
		p.backgroundLocked(s, id, cmp.Or(e.ItemID, s.processIDs[id]), "", "", status, e.ExitCode, e.TurnID)
	case "serverRequest/resolved":
		if len(e.RequestID) == 0 {
			return "malformed_request_resolution", nil, nil
		}
		p.cancelCardLocked(s, string(e.RequestID))
	case "warning", "configWarning", "deprecationNotice", "guardianWarning":
		if words := cmp.Or(e.WarningSummary, e.WarningText, e.Error.Message); words != "" {
			r.upsertLocked(s, -1, proto.Item{TS: r.cfg.Clock.Now().UTC(), Role: "system", Kind: proto.KindNotice,
				Text:   textfmt.Clip(textfmt.OneLine(words), 240),
				Facets: &proto.ItemFacets{TurnID: e.TurnID, Native: &proto.NativeRef{Agent: r.cfg.Dialect, Type: method}}})
		}
	case "error":
		if !e.WillRetry {
			s.row.TurnError = cmp.Or(e.Error.Message, e.Error.AdditionalDetails)
			s.restrictedState.NoteTurnErrorDetail(e.Error.Message, e.Error.AdditionalDetails)
		}
		code := proto.NoticeCodeRuntimeError
		if e.WillRetry {
			code = proto.NoticeCodeRetrying
		}
		r.upsertLocked(s, -1, proto.Item{TS: r.cfg.Clock.Now().UTC(), Role: "system", Kind: proto.KindNotice, Text: e.Error.Message,
			Facets: &proto.ItemFacets{TurnID: e.TurnID, Notice: &proto.NoticeFacet{Code: code}}})
	default:
		return "unknown_notification", nil, nil
	}
	if changed && s.ready {
		if activity {
			s.row.UpdatedAt = r.cfg.Clock.Now().UTC()
		}
		if progress {
			r.publishProgressLocked(s)
		} else {
			r.publishChangedLocked(p)
		}
	}
	return "", nil, nil
}

// publishProgressLocked shares one fixed window across all streams. The timer
// pointer identifies the batch even if Stop races a callback waiting for mu.
func (r *Runtime) publishProgressLocked(s *companionSession) {
	s.summary = nil
	if r.progress != nil {
		return
	}
	life := r.lifetime()
	if life == nil || life.Err() != nil {
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(100*time.Millisecond, func() {
		r.mu.Lock()
		defer r.unlockAndSend()
		if r.progress == timer && life.Err() == nil {
			r.publishChangedLocked(s.process)
		}
	})
	r.progress = timer
}

func (r *Runtime) stopProgressLocked() {
	if r.progress != nil {
		r.progress.Stop()
		r.progress = nil
	}
}

func (s *companionSession) startForegroundTurn(id string) {
	harness.BeginTurn(&s.row)
	s.turn, s.row.Status = id, proto.StatusWorking
	s.row.TurnInterrupted = false
}

func (p *companion) turnStateLocked(s *companionSession, turn nativeTurn, open bool) {
	var facets proto.SessionFacets
	if s.row.Facets != nil {
		facets = *s.row.Facets
	}
	state := proto.TurnState{ID: turn.ID, Open: open}
	switch {
	case turn.StartedAt > 0:
		state.StartedAt = time.Unix(turn.StartedAt, 0).UTC()
	case facets.Turn != nil && facets.Turn.ID == turn.ID:
		state.StartedAt = facets.Turn.StartedAt
	case open:
		state.StartedAt = p.r.cfg.Clock.Now().UTC()
	}
	facets.Turn = &state
	s.row.Facets = &facets
}

func (r *Runtime) deltaLocked(s *companionSession, text, phase string) {
	if s.ready && s.watched {
		if s.liveTurn.Turn > 0 {
			s.liveTurn.Rev++
		}
		r.notifyLocked("session.delta", proto.SessionTextDelta{SessionID: s.row.SessionID, Text: text, Phase: phase, LiveAnchor: s.liveTurn})
	}
}

func (p *companion) deltaLocked(s *companionSession, method string, e nativeEvent) {
	r := p.r
	if method == "item/reasoning/summaryTextDelta" || method == "item/reasoning/textDelta" {
		p.reasoningDeltaLocked(s, method == "item/reasoning/summaryTextDelta", e)
		return
	}
	key := method + ":" + e.ItemID
	s.deltas[key] += e.Delta
	text := s.deltas[key]
	switch method {
	case "item/agentMessage/delta":
		r.deltaLocked(s, text, "answer")
	case "item/plan/delta":
		r.deltaLocked(s, text, "plan")
	default:
		key := "output:" + e.ItemID
		at, found := s.live[key]
		if !found {
			at = len(s.items)
			s.live[key] = at
		}
		r.upsertLocked(s, at, proto.Item{ID: key, TS: r.cfg.Clock.Now().UTC(), Role: "tool", Kind: proto.KindToolResult,
			ToolUseID: e.ItemID, Text: text, Facets: &proto.ItemFacets{TurnID: e.TurnID, Native: &proto.NativeRef{Agent: r.cfg.Dialect, Type: method}}})
	}
}

type reasoningParts struct {
	summary map[int]string
	content map[int]string
}

func joinReasoningParts(parts map[int]string) string {
	sections := make([]string, 0, len(parts))
	for _, index := range slices.Sorted(maps.Keys(parts)) {
		if section := strings.TrimSpace(parts[index]); section != "" {
			sections = append(sections, section)
		}
	}
	return strings.Join(sections, "\n\n")
}

func (p *companion) reasoningDeltaLocked(s *companionSession, summary bool, e nativeEvent) {
	if e.Delta == "" {
		return
	}
	at := p.r.cfg.Clock.Now().UTC()
	parts := s.reasoning[e.ItemID]
	if pos, exists := s.live[e.ItemID]; exists {
		if parts == nil { // The native item has already completed.
			return
		}
		at = s.items[pos].TS
	}
	if parts == nil {
		parts = &reasoningParts{summary: make(map[int]string), content: make(map[int]string)}
		if s.reasoning == nil {
			s.reasoning = make(map[string]*reasoningParts)
		}
		s.reasoning[e.ItemID] = parts
	}
	sections, index := parts.content, e.ContentIndex
	if summary {
		sections, index = parts.summary, e.SummaryIndex
	}
	sections[index] += e.Delta
	text := joinReasoningParts(parts.summary)
	if text == "" {
		text = joinReasoningParts(parts.content)
	}
	p.itemLocked(s, e.ItemID, proto.Item{TS: at, Role: "assistant", Kind: proto.KindThinking, Text: text,
		Facets: &proto.ItemFacets{TurnID: e.TurnID, Native: &proto.NativeRef{Agent: p.r.cfg.Dialect, Type: "reasoning"}}})
}

func (s *companionSession) tokenUsage(event nativeEvent) {
	last := event.TokenUsage.Last
	telemetry := event.TokenUsage.Reading()
	if telemetry.UsedTokens != nil && *telemetry.UsedTokens >= 0 {
		harness.ObserveContext(&s.row, harness.ContextPositionOf(s.row), ContextSample(s.row, telemetry, s.contextConfig))
	}
	if total := event.TokenUsage.Total.Tokens; total > s.usageTotal {
		s.usageTotal = total
		if s.turn != "" && event.TurnID == s.turn {
			usage := proto.TokenUsage{Model: s.row.Model, ReportedFields: &proto.TokenUsageFields{}}
			for _, reading := range []struct {
				value *int64
				count *int64
				field *bool
			}{{telemetry.InputTokens, &usage.Input, &usage.ReportedFields.Input},
				{telemetry.CachedInputTokens, &usage.CacheRead, &usage.ReportedFields.Cached},
				{telemetry.OutputTokens, &usage.Output, &usage.ReportedFields.Output}} {
				if reading.value != nil && *reading.value >= 0 {
					*reading.count, *reading.field = *reading.value, true
				}
			}
			if telemetry.CacheWriteTokens != nil {
				usage.CacheWrite = *telemetry.CacheWriteTokens
			}
			s.turnUsage = append(s.turnUsage, usage)
		}
	}
	if telemetry.UsedTokens != nil {
		s.row.ContextTokens = proto.Tokens32(int(*telemetry.UsedTokens))
	}
	if telemetry.ContextWindow > 0 {
		s.row.ContextWindow = proto.Tokens32(int(telemetry.ContextWindow))
	}
	if last.Output != nil {
		s.row.OutputTokens = int(*last.Output)
	}
	facets := proto.SessionFacets{}
	if s.row.Facets != nil {
		facets = *s.row.Facets
	}
	facets.Context = &proto.ContextMeter{Used: int64(s.row.ContextTokens), Window: int64(s.row.ContextWindow),
		Source: proto.ContextSourceReported, InputTokens: telemetry.InputTokens,
		OutputTokens: telemetry.OutputTokens, CacheReadTokens: telemetry.CachedInputTokens}
	telemetry.ContextWindow = int64(s.row.ContextWindow)
	facets.ContextTelemetry, s.row.Facets = &telemetry, &facets
}

func (p *companion) planLocked(s *companionSession, e nativeEvent) {
	r := p.r
	at := r.cfg.Clock.Now().UTC()
	plan := proto.PlanFacet{Mode: proto.TurnPlanModeReplace, Explanation: e.Explanation, Entries: []proto.PlanEntry{}}
	for _, entry := range e.Plan {
		status := entry.Status
		if status == "inProgress" {
			status = proto.PlanEntryStatusInProgress
		}
		plan.Entries = append(plan.Entries, proto.PlanEntry{Title: entry.Step, Status: status})
	}
	facets := proto.SessionFacets{}
	if s.row.Facets != nil {
		facets = *s.row.Facets
	}
	facets.Plan = &proto.SessionPlan{Entries: plan.Entries, At: at}
	s.row.Facets = &facets
	r.upsertLocked(s, -1, proto.Item{TS: at, Role: "assistant", Kind: proto.KindNotice, Text: e.Explanation,
		Facets: &proto.ItemFacets{TurnID: e.TurnID, Plan: &plan}})
}

// The app-server item events.
func itemPhase(kind string, started bool) string {
	switch kind {
	case "reasoning":
		return proto.TurnPhaseThinking
	case "agentMessage":
		return proto.TurnPhaseResponding
	case "commandExecution", "fileChange", "mcpToolCall", "webSearch", "dynamicToolCall", "collabAgentToolCall", "sleep":
		if started {
			return proto.TurnPhaseExecuting
		}
		return proto.TurnPhaseThinking
	default:
		return ""
	}
}

func knownItem(kind string) bool {
	switch kind {
	case "userMessage", "agentMessage", "reasoning", "commandExecution", "fileChange", "mcpToolCall",
		"webSearch", "plan", "imageView", "imageGeneration", "contextCompaction", "terminalInteraction",
		"collabAgentToolCall", "subAgentActivity", "taskNotification", "hookPrompt", "functionCallOutput",
		"dynamicToolCall", "sleep", "enteredReviewMode", "exitedReviewMode":
		return true
	default:
		return false
	}
}

type itemSource int

const (
	itemStarted itemSource = iota
	itemCompleted
	itemReplay
)

// The companion assigns the final IDs and positions when it upserts the rows.
func (item *nativeItem) project(turn string, at time.Time) {
	var projected []proto.Item
	if record, ok := ThreadItemRecord(at, turn, item.Type, item.Raw); ok {
		var meta transcript.Meta
		meta.TrackTurnState()
		projected = transcript.ProjectCodexRecord(0, record, &meta)
	}
	if item.Type == "userMessage" {
		projected = append(projected, nativeImages(item.Raw, turn, at)...)
	}
	if len(projected) == 0 && item.Text != "" {
		kind := proto.KindText
		if item.Type == "reasoning" {
			kind = proto.KindThinking
		}
		projected = []proto.Item{{TS: at, Role: "assistant", Kind: kind, Text: item.Text}}
	}
	item.rows = projected
}

func (p *companion) projectLocked(s *companionSession, turn string, item nativeItem, started bool) bool {
	if started {
		return p.applyItemLocked(s, turn, item, itemStarted)
	}
	item.project(turn, p.r.cfg.Clock.Now().UTC())
	return p.applyItemLocked(s, turn, item, itemCompleted)
}

func (item *nativeItem) collaboration() bool {
	return item.Type == "collabAgentToolCall" || item.Type == "subAgentActivity"
}

func (p *companion) applyItemLocked(s *companionSession, turn string, item nativeItem, source itemSource) bool {
	started := source == itemStarted
	r := p.r
	if item.ID == "" || !knownItem(item.Type) {
		return false
	}
	if item.collaboration() {
		p.collaborationLocked(s, turn, item)
	}
	if item.Type == "mcpToolCall" { // kept while it runs: its approval names no tool (companion_approvals.go)
		if started {
			if s.mcpRunning == nil {
				s.mcpRunning = map[string]mcpCall{}
			}
			s.mcpRunning[item.ID] = mcpCall{server: item.Server, tool: item.Tool}
		} else {
			delete(s.mcpRunning, item.ID)
		}
	}
	if item.Type == "commandExecution" {
		processID := cmp.Or(item.ProcessID, item.ProcessIDAlt)
		summary := cmp.Or(item.Description, item.ToolSummary)
		status := item.Status
		if !started && processID != "" && status == "completed" && item.ExitCode == nil {
			// A completed tool item can hand back a PTY handle while its command is still running.
			status = "backgrounded"
		}
		if item.Background || status == "backgrounded" || processID != "" && s.processIDs[processID] != "" {
			p.backgroundLocked(s, cmp.Or(processID, item.ID), item.ID, item.Command, summary, status, item.ExitCode, turn)
		} else if !started {
			for id, itemID := range s.processIDs {
				if itemID == item.ID {
					p.backgroundLocked(s, id, item.ID, item.Command, summary, item.Status, item.ExitCode, turn)
				}
			}
		}
	}
	if processID := cmp.Or(item.ProcessID, item.ProcessIDAlt); item.Type == "terminalInteraction" && s.processIDs[processID] != "" {
		p.backgroundLocked(s, processID, s.processIDs[processID], item.Command, "", item.Status, item.ExitCode, turn)
	}
	if item.Type == "taskNotification" {
		if id := cmp.Or(item.Task.ID, item.Task.TaskID); id != "" {
			p.backgroundLocked(s, id, item.ID, "", textfmt.Clip(textfmt.OneLine(item.Task.Summary), 160), item.Task.Status, item.Task.Exit, turn)
			return true
		}
	}
	if started {
		if item.Type == "commandExecution" || item.Type == "fileChange" || item.Type == "mcpToolCall" || item.Type == "webSearch" {
			raw, _ := json.Marshal(map[string]string{"command": item.Command})
			p.itemLocked(s, item.ID, proto.Item{TS: r.cfg.Clock.Now().UTC(), Role: "assistant", Kind: proto.KindToolUse, ToolUseID: item.ID,
				ToolName: item.Type, ToolInput: raw, Facets: &proto.ItemFacets{TurnID: turn,
					Tool:   &proto.ToolFacet{Name: item.Type, Status: proto.ToolStatusRunning},
					Native: &proto.NativeRef{Agent: r.cfg.Dialect, Type: item.Type}}})
		}
		return true
	}
	projected := item.rows
	if item.Type == "reasoning" {
		delete(s.reasoning, item.ID)
		if pos, exists := s.live[item.ID]; exists && len(projected) > 0 {
			projected[0].TS = s.items[pos].TS
		}
	}
	for i, it := range projected {
		if it.Facets == nil {
			it.Facets = &proto.ItemFacets{}
		}
		it.Facets.Native = &proto.NativeRef{Agent: r.cfg.Dialect, Type: item.Type}
		it.Facets.TurnID = turn
		if item.Type == "userMessage" && item.ID == s.pendingInput {
			it.ClientMsgID = s.pendingInput
		}
		if it.Kind == proto.KindToolResult || it.Kind == proto.KindToolUse {
			it.ToolUseID = item.ID
		}
		if item.Type == "userMessage" && turn != "" && s.liveInputTurn != turn {
			if source == itemCompleted {
				r.deltaLocked(s, "", "")
			}
			seq := uint32(len(s.items) + 1)
			s.liveTurn = proto.LiveAnchor{Turn: seq, ClientMessageID: it.ClientMsgID}
			s.liveInputTurn = turn
			if source == itemCompleted {
				r.notifyLocked(proto.EventTurnStarted, proto.TurnBoundary{SessionID: s.row.SessionID, Turn: seq, InputSeq: seq, ClientMessageID: it.ClientMsgID})
			}
		}
		key := item.ID
		if it.Kind == proto.KindToolResult {
			key = "output:" + key
		} else if i > 0 {
			key += "#" + strconv.Itoa(i)
		}
		p.itemLocked(s, key, it)
		if it.Role == "assistant" && it.Kind == proto.KindText {
			s.row.LastText = textfmt.Clip(it.Text, 240)
		}
		if it.Role == "user" && it.Kind == proto.KindText && s.promptTitleLocked(it.Text) {
			r.keepLocked()
		}
	}
	if source == itemCompleted && item.Type == "agentMessage" {
		r.deltaLocked(s, "", "answer")
	}
	for key := range s.deltas {
		if strings.HasSuffix(key, ":"+item.ID) {
			delete(s.deltas, key)
		}
	}
	return true
}

func (p *companion) itemLocked(s *companionSession, key string, item proto.Item) {
	at, found := s.live[key]
	if !found {
		at = len(s.items)
		s.live[key] = at
	}
	item.ID = key
	p.r.upsertLocked(s, at, item)
}

func nativeImages(raw json.RawMessage, turn string, at time.Time) []proto.Item {
	var item struct {
		Content []struct {
			Type string `json:"type"`
			URL  string `json:"url"`
		} `json:"content"`
	}
	_ = json.Unmarshal(raw, &item)
	var images []proto.Item
	for _, value := range item.Content {
		url, data, valid := strings.Cut(value.URL, ";base64,")
		mime, inline := strings.CutPrefix(url, "data:image/")
		if value.Type == "image" && valid && inline && mime != "" {
			images = append(images, proto.Item{TS: at, Role: "user", Kind: proto.KindImage,
				Image:  &proto.Image{Mime: "image/" + mime, Data: data},
				Facets: &proto.ItemFacets{TurnID: turn, Input: &proto.InputFacet{Via: proto.InputViaTyped}}})
		}
	}
	return images
}

// TokenUsageUpdate is the native app-server's latest request and current window.
type TokenUsageUpdate struct {
	Window int64 `json:"modelContextWindow"`
	Total  struct {
		Tokens int64 `json:"totalTokens"`
	} `json:"total"`
	Last struct {
		Input         *int64 `json:"inputTokens"`
		Output        *int64 `json:"outputTokens"`
		Cached        *int64 `json:"cachedInputTokens"`
		CacheWrite    *int64 `json:"cacheWriteInputTokens"`
		CacheCreation *int64 `json:"cacheCreationInputTokens"`
		Reasoning     *int64 `json:"reasoningOutputTokens"`
	} `json:"last"`
}

func (u TokenUsageUpdate) Reading() proto.ContextTelemetry {
	last := u.Last
	reading := proto.ContextTelemetry{ContextWindow: u.Window, UsedTokens: last.Input, OutputTokens: last.Output,
		CachedInputTokens: last.Cached, CacheWriteTokens: cmp.Or(last.CacheWrite, last.CacheCreation), ReasoningTokens: last.Reasoning}
	if last.Input != nil && last.Cached != nil {
		fresh := *last.Input - *last.Cached
		if reading.CacheWriteTokens != nil {
			fresh -= *reading.CacheWriteTokens
		}
		reading.InputTokens = proto.Int64(max(0, fresh))
	}
	return reading
}
