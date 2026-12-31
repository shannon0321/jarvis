package claude

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

type envelope struct {
	CommandMenu
	Type                   string          `json:"type"`
	Subtype                string          `json:"subtype"`
	UUID                   string          `json:"uuid"`
	SessionID              string          `json:"session_id"`
	NewConversationID      string          `json:"new_conversation_id"`
	NewConversationIDCamel string          `json:"newConversationId"`
	Trigger                string          `json:"trigger"`
	Key                    string          `json:"key"`
	Text                   string          `json:"text"`
	Content                json.RawMessage `json:"content"`
	Parent                 string          `json:"parent_tool_use_id"`
	Model                  string          `json:"model"`
	Version                string          `json:"claude_code_version"`
	PermissionMode         string          `json:"permissionMode"`
	Message                struct {
		ID      string          `json:"id"`
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
		Usage   *usage          `json:"usage"`
	} `json:"message"`
	Event       streamEvent     `json:"event"`
	Response    controlResponse `json:"response"`
	Request     controlRequest  `json:"request"`
	RequestID   string          `json:"request_id"`
	CommandUUID string          `json:"command_uuid"`
	State       string          `json:"state"`
	Result      string          `json:"result"`
	Errors      []string        `json:"errors"`
	Error       bool            `json:"is_error"`
	Synthetic   bool            `json:"isSynthetic"`
	Replay      bool            `json:"isReplay"`
	Duration    *int64          `json:"duration_ms"`
	Usage       *usage          `json:"usage"`
	UsageReport json.RawMessage `json:"usage_report"`
	RateLimit   struct {
		Status string `json:"status"`
	} `json:"rate_limit_info"`
	ModelUsage map[string]struct {
		Input      *int64 `json:"inputTokens"`
		Output     *int64 `json:"outputTokens"`
		CacheRead  *int64 `json:"cacheReadInputTokens"`
		CacheWrite *int64 `json:"cacheCreationInputTokens"`
		Window     int    `json:"contextWindow"`
	} `json:"modelUsage"`
	Compact struct {
		Trigger string `json:"trigger"`
		Pre     int    `json:"pre_tokens"`
		Post    int    `json:"post_tokens"`
	} `json:"compact_metadata"`
	nativeTask
	Tasks              []nativeTask    `json:"tasks"`
	ToolUseResult      json.RawMessage `json:"tool_use_result"`
	SavedToolUseResult json.RawMessage `json:"toolUseResult"`
	ToolDenialKind     json.RawMessage `json:"toolDenialKind"`
}

type usage struct {
	Input      *int64 `json:"input_tokens"`
	Output     *int64 `json:"output_tokens"`
	CacheRead  *int64 `json:"cache_read_input_tokens"`
	CacheWrite *int64 `json:"cache_creation_input_tokens"`
}

func tokenValue(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

func (u usage) contextSize() int {
	return int(tokenValue(u.Input) + tokenValue(u.CacheRead) + tokenValue(u.CacheWrite))
}

func (u usage) tokens(id, model string) proto.TokenUsage {
	return proto.TokenUsage{ID: id, Model: model, Input: tokenValue(u.Input), Output: tokenValue(u.Output),
		CacheRead: tokenValue(u.CacheRead), CacheWrite: tokenValue(u.CacheWrite),
		ReportedFields: &proto.TokenUsageFields{Input: u.Input != nil, Output: u.Output != nil, Cached: u.CacheRead != nil}}
}

type streamEvent struct {
	Type    string `json:"type"`
	Index   int    `json:"index"`
	Content block  `json:"content_block"`
	Error   struct {
		Message string `json:"message"`
	} `json:"error"`
	Message struct {
		ID    string `json:"id"`
		Model string `json:"model"`
		Usage usage  `json:"usage"`
	} `json:"message"`
	Usage struct {
		Output *int64 `json:"output_tokens"`
	} `json:"usage"`
	Delta struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		Thinking string `json:"thinking"`
		JSON     string `json:"partial_json"`
	} `json:"delta"`
}

type partialBlock struct {
	block
	json  strings.Builder
	text  strings.Builder
	shown bool
}

type partialMessage struct {
	model   string
	counted bool // it brought its own usage
	blocks  map[int]*partialBlock
}

type decoder struct {
	*connection
	s               *session
	w               *worker
	streams         map[string]*partialMessage
	tools           map[string]tool
	tasks           map[string]string
	plans           map[string]*transcript.PlanTracker
	seen            map[string]bool
	rateLimitWarned map[string]bool
	saveState       bool
	lastAnswer      string
}

func (c *connection) follow(s *session, w *worker) {
	d := decoder{connection: c, s: s, w: w, streams: make(map[string]*partialMessage), tools: make(map[string]tool),
		tasks: make(map[string]string), plans: make(map[string]*transcript.PlanTracker), seen: make(map[string]bool),
		rateLimitWarned: make(map[string]bool)}
	stop := context.AfterFunc(c.ctx, w.stop)
	defer stop()
	defer w.cancel()
	r := bufio.NewReaderSize(w.proc.Output(), 64<<10)
	var eof bool
	for {
		line, large, err := readLine(r)
		if len(line) != 0 || err == nil {
			d.consume(line, large)
		}
		if err != nil {
			eof = errors.Is(err, io.EOF)
			if !eof && c.ctx.Err() == nil && (w.ctx == nil || w.ctx.Err() == nil) {
				c.cfg.Logf("claude: stdout: %v", err)
				w.stop()
			}
			break
		}
	}
	w.exit = w.proc.Wait()
	if w.forget != nil {
		w.forget()
	}
	close(w.done)
	if s == nil {
		return
	}
	s.mu.Lock()
	id, launcher, current, launching := s.row.SessionID, s.row.Launcher, s.worker == w, s.launching != nil
	interrupted := s.turn != ""
	s.mu.Unlock()
	if !current || launching && !w.heard.Load() {
		return // ready says so in the latter case, and starts it again
	}
	if !launching {
		c.ended(s, w, eof && w.exit == nil && c.ctx.Err() == nil && (w.ctx == nil || w.ctx.Err() == nil))
	}
	if s.modelResult == nil && c.ctx.Err() == nil && (w.exit != nil || interrupted || !w.heard.Load()) {
		c.cfg.Logf("claude: process exited: %s session_id=%q launcher=%q stderr=%q", w.status(), id, launcher, stderrSummary(w.stderr.String()))
	}
}

// ended leaves the session as its process w did. clean: the process ended by itself, without an error.
func (c *connection) ended(s *session, w *worker, clean bool) {
	s.mu.Lock()
	if s.worker != w {
		s.mu.Unlock()
		return
	}
	interrupted, end := s.turn != "", harness.ProcessLost
	if clean && s.quiet(c.cfg.Clock.Now()) {
		end = harness.ProcessExitedQuietly
	}
	if interrupted {
		f := &proto.ItemFacets{Notice: &proto.NoticeFacet{Code: proto.NoticeCodeRuntimeError, Severity: proto.NoticeSeverityWarning}}
		c.append(s, "", "", proto.Item{Kind: proto.KindNotice, Role: "system", Facets: f})
		s.row.TurnErrorCode = "claude_process_exited"
		if s.row.TurnError == "" {
			s.row.TurnError = i18n.T(i18n.Default, "rpc-errors.companion_turn_lost")
		}
	}
	s.worker = nil
	c.bridge.ProcessEnded(&s.row, interrupted, end)
	c.finishTurn(s, s.row.Status)
	s.discardQueue()
	s.cancelCards(w)
	c.clearDeltas(s)
	var rec *stored
	if s.modelResult == nil && c.ctx.Err() == nil {
		v := s.record()
		rec = &v
	}
	s.mu.Unlock()
	if rec != nil {
		c.keepLogged(*rec)
	}
	if s.modelResult != nil {
		select {
		case s.modelResult <- checkResult{Error: "claude_process_exited"}:
		default:
		}
		return
	}
	c.publishSoon()
}

// Drain an oversized frame before decoding the next one.
func readLine(r *bufio.Reader) ([]byte, bool, error) {
	const limit = 32 << 20
	var line []byte
	var large bool
	for {
		part, err := r.ReadSlice('\n')
		if !large {
			if len(line)+len(part) > limit {
				line, large = line[:512], true
			} else {
				line = append(line, part...)
			}
		}
		if err != bufio.ErrBufferFull {
			return line, large, err
		}
	}
}

func (d *decoder) consume(line []byte, large bool) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 || transcript.ClaudeInterruptDiagnostic(string(line)) {
		return
	}
	var e envelope
	kind, reason := "invalid_json", "malformed_json"
	if large {
		kind, reason = "oversized", "line_too_large"
	} else if json.Unmarshal(line, &e) == nil {
		kind = cmp.Or(e.Type, "missing_type")
		reason = ""
	}
	if !d.w.heard.Load() {
		if e.Type == "" {
			return // Launcher startup output precedes the first native stream-json frame.
		}
		d.w.heard.Store(true)
	}
	if e.Type == "control_response" && e.Response.ID == handshake {
		d.w.acknowledge(e.Response)
		return
	}
	if e.Type == "control_response" && reason == "" {
		if e.Response.ID == "" || e.Response.Subtype != "success" && e.Response.Subtype != "error" {
			reason = "invalid_control_response"
		}
	}
	if reason == "" && (e.Type == "keep_alive" || transcript.ClaudeTelemetry(e.Type) || e.Type == "system" && transcript.ClaudeSystemTelemetry(e.Subtype) || e.Type == "stream_event" && e.Event.Type == "ping") {
		return
	}
	if d.s == nil {
		if e.Type == "control_response" && reason == "" {
			d.w.acknowledge(e.Response)
		} else if reason != "" || e.Type != "system" || (e.Subtype != "init" && e.Subtype != "session_state" && e.Subtype != "session_state_changed") {
			d.unhandled("", "", kind, cmp.Or(reason, "unexpected_catalog_event"), line)
		}
		return
	}
	s := d.s
	s.mu.Lock()
	if s.worker != d.w {
		s.mu.Unlock()
		return
	}
	d.w.used.Touch(d.cfg.Clock.Now())
	if stop := s.interruption; stop != nil && stop.worker == d.w && e.Parent == "" {
		switch e.Type {
		case "result":
			stop.result()
			d.lastAnswer = ""
			delete(d.streams, "")
		case "control_response":
			d.w.acknowledge(e.Response)
		case "control_cancel_request":
			d.cancelCard(e.RequestID)
		case "system":
			if e.Subtype != "background_tasks_changed" && !strings.HasPrefix(e.Subtype, "task_") {
				s.mu.Unlock()
				return
			}
			// Detached task notifications still belong to their native tasks.
			changed, _, _ := d.project(e, line)
			s.mu.Unlock()
			if changed {
				d.publishSoon()
			}
			return
		}
		s.mu.Unlock()
		return
	}
	if reason == "" && d.w.matcher != nil && e.Parent == "" {
		if e.Type == "result" && e.Error {
			if d.recoverRejected(&e) {
				s.mu.Unlock()
				d.publishSoon()
				return
			}
		} else if e.Type == "stream_event" && e.Event.Type == "error" {
			if _, matched := d.w.matcher.Match(e.Event.Error.Message); matched {
				s.recovery.tracker.NoteTurnErrorDetail(e.Event.Error.Message)
				s.mu.Unlock()
				return
			}
		}
	}
	changed := false
	if reason == "" {
		changed, kind, reason = d.project(e, line)
	}
	turn := s.turn
	id, launcher := s.row.SessionID, s.row.Launcher
	if reason != "" {
		severity := proto.NoticeSeverityInfo
		if reason == "unrecognized_control_request" {
			severity = proto.NoticeSeverityWarning
		}
		d.noticeWithSeverity("", "", kind, proto.NoticeCodeUnknownEvent, severity, "", map[string]string{"type": kind, "event": kind, "event_kind": kind, "reason": reason})
		changed = true
	}
	var saveRec *stored
	if d.saveState && s.modelResult == nil {
		v := s.record()
		saveRec = &v
	}
	d.saveState = false
	s.mu.Unlock()
	if saveRec != nil {
		d.keepLogged(*saveRec)
	}
	if reason != "" {
		d.unhandled(id, turn, kind, reason, line)
	} else if e.Type == "rate_limit_event" || (e.Type == "assistant" && e.UsageReport != nil) {
		d.usageWindows(launcher, line)
	}
	if changed && s.modelResult == nil {
		d.publishSoon()
	}
}

func (d *decoder) unhandled(sessionID, turn, kind, reason string, line []byte) {
	if d.cfg.OnUnhandledEvent != nil {
		excerpt := strings.TrimSpace(string(line[:min(len(line), 512)]))
		d.cfg.OnUnhandledEvent(UnhandledEvent{Harness: "claude", SessionID: sessionID, TurnID: turn,
			EventKind: kind, Reason: reason, RawExcerpt: excerpt, At: d.cfg.Clock.Now()})
	}
}

func (d *decoder) project(e envelope, line []byte) (bool, string, string) {
	s := d.s
	child := ""
	if e.Parent != "" {
		child = d.child(e.Parent)
	}
	switch e.Type {
	case "stream_event":
		changed, reason := d.stream(child, e.Event)
		return changed, "stream_event." + e.Event.Type, reason
	case "assistant", "user", "user_message_replay", "tool_result", "tool_progress", "tool_use_summary":
		changed, reason := d.message(child, e)
		return changed, e.Type, reason
	case "system":
		changed, reason := d.system(child, e, line)
		return changed, "system." + e.Subtype, reason
	case "conversation_reset":
		if child == "" {
			if next := cmp.Or(e.NewConversationID, e.NewConversationIDCamel, e.SessionID); validUUID(next) {
				s.launch.NativeID = next
				s.launch.ResumeID, s.launch.ResumeAt, s.launch.Fork = "", "", false
				s.pending = nil
				s.native = false
				d.saveState = true
			}
			s.row.ModelFallback = nil
			s.row.Compaction = nil
			s.row.ContextTokens = 0
			s.setFacets(func(f *proto.SessionFacets) { f.Context, f.ContextTelemetry = nil, nil })
			s.nativeIDs = make(map[string]string)
			delete(d.streams, "")
			d.lastAnswer = ""
		}
		d.mark(child, e.Type, e.Trigger)
	case "result":
		d.result(child, e)
		return true, e.Type, ""
	case "rate_limit_event":
		switch e.RateLimit.Status {
		case "rejected":
			delete(d.rateLimitWarned, child)
			d.notice(child, e.UUID, e.Type, proto.NoticeCodeUsageLimit, "", map[string]string{"status": e.RateLimit.Status})
		case "allowed_warning":
			if d.rateLimitWarned[child] {
				d.mark(child, e.Type, e.RateLimit.Status)
			} else {
				d.rateLimitWarned[child] = true
				d.notice(child, e.UUID, e.Type, proto.NoticeCodeUsageLimitWarning, "", map[string]string{"status": e.RateLimit.Status})
			}
		default:
			delete(d.rateLimitWarned, child)
			d.mark(child, e.Type, e.RateLimit.Status)
		}
	case "control_response":
		if IsContextAnswer(e.Response.ID) {
			return d.contextAnswer(e.Response.Response), e.Type, ""
		}
		d.w.acknowledge(e.Response)
		d.mark(child, e.Type, e.Response.Subtype)
	case "control_request":
		if e.Request.Subtype != "can_use_tool" || e.RequestID == "" || e.Request.ToolName == "" {
			return false, "control_request." + e.Request.Subtype, "unrecognized_control_request"
		}
		d.interact(child, e)
	case "control_cancel_request":
		d.cancelCard(e.RequestID)
		d.mark(child, e.Type, "")
	case "command_lifecycle":
		in := s.sent[e.CommandUUID]
		switch e.State {
		case "queued":
			if in != nil && !in.recorded && !in.cancelled && !slices.Contains(s.order, in.id) {
				in.queued = true
				s.order = append(s.order, in.id)
				s.updateQueue()
			}
		case "started":
			if in != nil {
				d.recordInput(s, in)
			} else {
				d.begin(s, e.CommandUUID)
			}
		case "completed":
			if in != nil {
				d.recordInput(s, in)
			}
		case "cancelled", "discarded":
			if in != nil {
				in.cancelled = true
				s.order = slices.DeleteFunc(s.order, func(id string) bool { return id == in.id })
				s.updateQueue()
			}
		default:
			return false, "command_lifecycle." + e.State, "unrecognized_command_state"
		}
	default:
		return false, cmp.Or(e.Type, "missing_type"), "unrecognized_type"
	}
	return true, e.Type, ""
}

func (d *decoder) stream(child string, e streamEvent) (bool, string) {
	s := d.s
	msg := d.streams[child]
	phaseChanged := false
	switch e.Type {
	case "error":
		// Claude reports the final turn outcome separately, after any retry.
		d.notice(child, "", "stream_event.error", proto.NoticeCodeAPIError, e.Error.Message, nil)
		return true, ""
	case "message_start":
		d.flush(child)
		if child == "" {
			d.begin(s, e.Message.ID)
			s.row.SetTurnPhase(proto.TurnPhaseThinking, "")
			if e.Message.Model != "" && e.Message.Model != "<synthetic>" {
				s.row.Model = e.Message.Model
			}
			// Only its start names a reply's model: the rest of it can come after a switch to another.
			harness.ObserveContext(&s.row, harness.ContextPositionOf(s.row), proto.NativeObservation{NativeModel: ContextModel(s.row, s.row.Model)})
			u := e.Message.Usage
			d.setContext(u.contextSize(), 0, &u)
			d.askContext(s, d.w)
		} else {
			d.updateChild(child, func(a *proto.Subagent) { a.Model = cmp.Or(e.Message.Model, a.Model) })
		}
		d.streams[child] = &partialMessage{model: e.Message.Model, counted: e.Message.Usage.contextSize() > 0, blocks: make(map[int]*partialBlock)}
		d.delta(child, "answer", "")
		return true, ""
	case "content_block_start":
		if msg == nil {
			return false, "missing_message_start"
		}
		switch e.Content.Type {
		case "text", "thinking", "tool_use", "server_tool_use", "redacted_thinking",
			"tool_result", "server_tool_result", "web_search_tool_result", "web_fetch_tool_result",
			"code_execution_tool_result", "bash_code_execution_tool_result", "text_editor_code_execution_tool_result":
		default:
			return false, "unrecognized_block_type"
		}
		if strings.HasSuffix(e.Content.Type, "tool_use") {
			s.recovery.unsafe = true
		}
		if child == "" && s.turn != "" {
			phaseChanged = s.row.SetTurnPhase(claudeBlockPhase(e.Content.Type), "")
			switch e.Content.Type {
			case "text":
				phaseChanged = d.clearActivity() || phaseChanged
			case "tool_use", "server_tool_use":
				phaseChanged = d.startToolActivity(e.Content.ID, e.Content.Name, e.Content.Input) || phaseChanged
			}
		}
		part := &partialBlock{block: e.Content}
		msg.blocks[e.Index] = part
		switch e.Content.Type {
		case "text":
			part.text.WriteString(e.Content.Text)
			d.delta(child, "answer", part.text.String())
		case "thinking":
			part.text.WriteString(e.Content.Thinking)
			d.delta(child, "thinking", part.text.String())
		}
	case "content_block_delta":
		if msg == nil || msg.blocks[e.Index] == nil {
			return false, "missing_block_start"
		}
		part := msg.blocks[e.Index]
		switch e.Delta.Type {
		case "text_delta":
			part.text.WriteString(e.Delta.Text)
			d.delta(child, "answer", part.text.String())
		case "thinking_delta":
			part.text.WriteString(e.Delta.Thinking)
			d.delta(child, "thinking", part.text.String())
		case "input_json_delta":
			part.json.WriteString(e.Delta.JSON)
			// The completed tool item owns these bytes. Text deltas carry prose.
		case "signature_delta", "citations_delta":
			// Transport metadata accompanies the corresponding thinking or text block.
		default:
			return false, "unrecognized_delta_type"
		}
	case "content_block_stop":
		if msg == nil || msg.blocks[e.Index] == nil {
			return false, "missing_block_start"
		}
		if part := msg.blocks[e.Index]; child == "" && s.turn != "" && (part.Type == "tool_use" || part.Type == "server_tool_use") {
			done := part.completed()
			phaseChanged = d.startToolActivity(done.ID, done.Name, done.Input) || phaseChanged
		}
	case "message_delta":
		if child == "" && e.Usage.Output != nil && s.row.Facets != nil && s.row.Facets.Context != nil {
			s.setFacets(func(f *proto.SessionFacets) {
				meter := *f.Context
				meter.OutputTokens = e.Usage.Output
				f.Context = &meter
			})
		}
	case "message_stop":
		// The complete message or turn result commits the blocks and clears the stream.
	default:
		return false, "unrecognized_stream_event"
	}
	return phaseChanged, ""
}

func claudeBlockPhase(kind string) string {
	switch kind {
	case "text":
		return proto.TurnPhaseResponding
	case "tool_use", "server_tool_use":
		return proto.TurnPhaseExecuting
	default:
		return proto.TurnPhaseThinking
	}
}

func (d *decoder) delta(child, phase, text string) {
	d.sendDelta(d.s, child, phase, text)
}

func (c *connection) sendDelta(s *session, child, phase, text string) {
	if s.modelResult != nil {
		return
	}
	id := s.row.SessionID
	if child != "" {
		id += "@" + child
	}
	anchor := proto.LiveAnchor{}
	if child == "" && s.liveTurn.Turn > 0 {
		s.liveTurn.Rev++
		anchor = s.liveTurn
	}
	_ = c.peer.NotifyContext(c.ctx, "session.delta", proto.SessionTextDelta{SessionID: id, Phase: phase, Text: text, LiveAnchor: anchor})
}

func (c *connection) clearDeltas(s *session) {
	c.sendDelta(s, "", "answer", "")
	for _, child := range s.row.Subagents {
		c.sendDelta(s, child.ID, "answer", "")
	}
}

func (p *partialBlock) completed() block {
	b := p.block
	switch b.Type {
	case "text":
		b.Text = p.text.String()
	case "thinking":
		b.Thinking = p.text.String()
	case "tool_use", "server_tool_use":
		if raw := []byte(p.json.String()); json.Valid(raw) {
			b.Input = raw
		}
	}
	return b
}

func (d *decoder) flush(child string) {
	if msg := d.streams[child]; msg != nil {
		delete(d.streams, child)
		for _, idx := range slices.Sorted(maps.Keys(msg.blocks)) {
			if part := msg.blocks[idx]; !part.shown {
				d.content(child, "", "assistant", msg.model, part.completed(), nil)
			}
		}
	}
}

func blocks(raw json.RawMessage) ([]block, error) {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return []block{{Type: "text", Text: text}}, nil
	}
	var list []block
	err := json.Unmarshal(raw, &list)
	return list, err
}

func (d *decoder) message(child string, e envelope) (bool, string) {
	s := d.s
	meta := e.ToolUseResult
	if len(meta) == 0 {
		meta = e.SavedToolUseResult
	}
	if e.Type == "tool_progress" || e.Type == "tool_use_summary" {
		d.mark(child, e.Type, e.Subtype)
		return true, ""
	}
	if e.Type == "tool_result" {
		b := block{ToolUseID: e.ToolID, Content: meta, IsError: e.Error, synthetic: e.Synthetic || e.Replay}
		if !e.Synthetic {
			b.receipt = d.workReceipt(child, b, meta, e.ToolDenialKind)
		}
		d.toolResult(child, e.UUID, b, meta)
		return true, ""
	}
	if e.UUID != "" && d.seen[e.UUID] {
		return false, ""
	}
	list, err := blocks(e.Message.Content)
	if err != nil {
		return false, "invalid_message_content"
	}
	if e.UUID != "" {
		d.seen[e.UUID] = true
	}
	results := 0
	for _, b := range list {
		if b.Type == "tool_result" || strings.HasSuffix(b.Type, "_tool_result") {
			results++
		}
	}
	if e.Type == "assistant" && child == "" {
		d.begin(s, e.Message.ID)
		if !e.Synthetic && !e.Replay && e.Message.Model != "<synthetic>" {
			if e.Message.Model != "" && s.row.ModelFallback != nil && s.row.ModelFallback.FallbackModel != e.Message.Model {
				s.row.ModelFallback = nil
			}
			if u := e.Message.Usage; u != nil {
				d.setContext(u.contextSize(), 0, u)
			}
		}
	}
	if child == "" && !e.Synthetic && !e.Replay {
		s.native = true
	}
	in := s.sent[e.UUID]
	if child == "" && in != nil && e.Type != "assistant" {
		d.recordInput(s, in)
	}
	unknown := ""
	for _, b := range list {
		if e.Type != "assistant" && b.Type == "text" && d.taskXML(child, e.UUID, b.Text) {
			continue
		}
		if e.Type != "assistant" && (in != nil || e.Replay || e.Synthetic || e.Type == "user_message_replay") && b.Type != "tool_result" {
			continue
		}
		if e.Type == "assistant" {
			if partial := d.streams[child]; partial != nil {
				for _, i := range slices.Sorted(maps.Keys(partial.blocks)) {
					p := partial.blocks[i]
					pb := p.completed()
					if !p.shown && pb.Type == b.Type && pb.ID == b.ID && pb.Text == b.Text && pb.Thinking == b.Thinking {
						p.shown = true
						break
					}
				}
			}
		}
		role := "assistant"
		if e.Type != "assistant" {
			role = "user"
		}
		b.synthetic = e.Synthetic || e.Replay || e.Type == "user_message_replay" || e.Message.Model == "<synthetic>"
		if e.Type == "user" && !e.Synthetic && results == 1 && b.Type == "tool_result" {
			b.receipt = d.workReceipt(child, b, meta, e.ToolDenialKind)
		}
		if strings.HasSuffix(b.Type, "tool_use") || strings.HasSuffix(b.Type, "tool_result") {
			s.recovery.unsafe = true
		}
		if !d.content(child, e.UUID, role, e.Message.Model, b, meta) {
			unknown = "unrecognized_content_block"
		}
	}
	if e.Type == "assistant" {
		d.delta(child, "answer", "")
	}
	return true, unknown
}

func (d *decoder) workReceipt(child string, b block, raw, denial json.RawMessage) *proto.WorkReceipt {
	call := d.tools[b.ToolUseID]
	if call.receiptTool == "" || call.parent != child || b.ToolUseID == "" {
		return nil
	}
	return transcript.ClaudeWorkReceipt(raw, b.Content, denial, call.receiptTool, b.IsError)
}

func (d *decoder) content(child, native, role, model string, b block, meta json.RawMessage) bool {
	if child == "" && role == "assistant" && d.s.turn != "" {
		d.s.row.SetTurnPhase(claudeBlockPhase(b.Type), "")
	}
	item := proto.Item{Role: role, Model: model, Facets: &proto.ItemFacets{Native: &proto.NativeRef{Agent: "claude", Type: b.Type}}}
	switch b.Type {
	case "text":
		item.Kind, item.Text = proto.KindText, b.Text
		if child == "" && role == "assistant" && !b.synthetic && model != "<synthetic>" && strings.TrimSpace(b.Text) != "" {
			d.lastAnswer = b.Text
			d.clearActivity()
		}
		if role == "user" {
			d.begin(d.s, native)
			if child == "" {
				d.clearActivity()
			}
			item.Facets.Input = &proto.InputFacet{Via: proto.InputViaTyped}
		}
		if child != "" {
			d.updateChild(child, func(a *proto.Subagent) { a.LastText = b.Text })
		}
	case "thinking", "redacted_thinking":
		item.Kind, item.Text = proto.KindThinking, b.Thinking
		item.Facets.Progress = &proto.ProgressFacet{Phase: proto.ProgressPhaseThinking}
	case "image":
		if b.Source == nil {
			return false
		}
		item.Kind, item.Image = proto.KindImage, &proto.Image{Mime: b.Source.Mime, Data: b.Source.Data}
	case "tool_use", "server_tool_use":
		item.Kind, item.ToolUseID, item.ToolName, item.ToolInput = proto.KindToolUse, b.ID, b.Name, b.Input
		item.Facets.Tool = toolFacet(b.Name, proto.ToolStatusRunning)
		d.toolUse(child, b, &item)
	case "tool_result", "server_tool_result", "web_search_tool_result", "web_fetch_tool_result", "code_execution_tool_result", "bash_code_execution_tool_result", "text_editor_code_execution_tool_result":
		d.toolResult(child, native, b, meta)
		return true
	default:
		return false
	}
	d.append(d.s, child, native, item)
	return true
}

func (d *decoder) setContext(used, window int, request *usage) {
	s := d.s
	if used > 0 {
		s.row.ContextTokens = proto.Tokens32(used)
	}
	if request != nil && used > 0 {
		harness.ObserveContext(&s.row, harness.ContextPositionOf(s.row), proto.NativeObservation{
			Basis: contextpolicy.BasisTotal, UsedTokens: proto.Int64(int64(used))})
	}
	if window > 0 {
		s.row.ContextWindow = proto.Tokens32(window)
	}
	s.setFacets(func(f *proto.SessionFacets) {
		meter := proto.ContextMeter{Source: proto.ContextSourceReported}
		prev := f.ContextTelemetry
		if f.Context != nil {
			meter = *f.Context
		}
		meter.Used, meter.Window = int64(s.row.ContextTokens), int64(s.row.ContextWindow)
		telemetry := proto.ContextTelemetry{}
		if s.row.ContextWindow > 0 {
			telemetry.ContextWindow = int64(s.row.ContextWindow)
		}
		if prev != nil {
			if prev.ContextWindow == 0 || int64(s.row.ContextWindow) == 0 || prev.ContextWindow == int64(s.row.ContextWindow) {
				telemetry.CompactThresholdTokens = prev.CompactThresholdTokens
			}
			if request != nil || used == 0 {
				telemetry.Segments = prev.Segments
			}
			if request == nil && used == 0 {
				telemetry.CacheWriteTokens = prev.CacheWriteTokens
			}
		}
		if request != nil {
			meter.InputTokens, meter.OutputTokens, meter.CacheReadTokens = request.Input, request.Output, request.CacheRead
			telemetry.CacheWriteTokens = request.CacheWrite
		}
		if telemetry.CacheWriteTokens != nil || telemetry.CompactThresholdTokens > 0 || len(telemetry.Segments) > 0 {
			f.ContextTelemetry = &telemetry
		} else {
			f.ContextTelemetry = nil
		}
		f.Context = &meter
	})
}

func (d *decoder) system(child string, e envelope, line []byte) (bool, string) {
	s := d.s
	switch e.Subtype {
	case "init":
		if child == "" && d.w != nil && (e.Names != nil || e.Commands != nil) {
			d.w.commands = e.CommandMenu.Rows()
		}
		if child == "" && validUUID(e.SessionID) && e.SessionID != s.transcript() {
			s.launch.NativeID = e.SessionID
			s.startReading()
			d.saveState = true
		}
		if s.overviewControl = HasContextUsage(e.Version); !s.overviewControl {
			s.setFacets(func(f *proto.SessionFacets) { f.InstructionFiles = nil }) // this one never says them
		}
		s.row.Model = cmp.Or(e.Model, s.row.Model)
		s.row.PermissionMode = cmp.Or(e.PermissionMode, s.row.PermissionMode)
		s.activePermission = e.PermissionMode
		if child == "" {
			d.askContext(s, d.w)
		}
		if s.modelResult == nil && s.row.StartPhase() == proto.StartSpawned {
			s.row.SetStartPhase(proto.StartToolsReady)
			_ = d.peer.Notify(proto.EventStartPhase, proto.StartPhaseEvent{SessionID: s.row.SessionID, Phase: s.row.StartPhase()})
		}
		item := proto.Item{Kind: proto.KindNotice, Role: "system", Facets: &proto.ItemFacets{
			Native: &proto.NativeRef{Agent: "claude", Type: "system", Name: e.Subtype, Version: e.Version}}}
		d.append(s, child, e.UUID, item)
	case "compact_boundary":
		if child == "" {
			d.flush(child) // the reply before it, and with it the count that reply brought
			s.row.Compaction = nil
			boundary := &proto.ContextBoundary{Source: "system.compact_boundary", Trigger: e.Compact.Trigger}
			if e.Compact.Pre > 0 {
				boundary.PreTokens = proto.Int64(int64(e.Compact.Pre))
			}
			if e.Compact.Post > 0 {
				boundary.PostTokens = proto.Int64(int64(e.Compact.Post))
			}
			harness.ObserveContext(&s.row, harness.ContextPositionOf(s.row), proto.NativeObservation{CompactBoundary: boundary})
			s.row.ContextTokens = proto.Tokens32(e.Compact.Post)
			d.setContext(e.Compact.Post, 0, nil)
			d.askContext(s, d.w)
		}
		d.append(s, child, e.UUID, proto.Item{Role: "system", Kind: proto.KindNotice,
			Compact: &proto.Compact{Trigger: e.Compact.Trigger, PreTokens: e.Compact.Pre},
			Facets: &proto.ItemFacets{Notice: &proto.NoticeFacet{Code: proto.NoticeCodeCompacted, Severity: proto.NoticeSeverityInfo},
				Native: &proto.NativeRef{Agent: "claude", Type: "system", Name: e.Subtype}}})
	case "status":
		if child == "" && e.Status == "compacting" && s.row.Compaction == nil {
			s.row.Compaction = &proto.Compaction{State: proto.CompactionRunning, StartedAt: d.cfg.Clock.Now().UTC()}
		}
	case "api_retry":
		d.notice(child, e.UUID, "system.api_retry", proto.NoticeCodeRetrying, "", nil)
	case "model_refusal_fallback", "model_refusal_no_fallback":
		d.modelRefusal(child, e.UUID, e.Subtype, line)
	case "model_fallback", "model_consent_fallback":
		d.modelFallback(child, e.UUID, e.Subtype, line)
	case "notification":
		if child == "" && e.Key == "error-compacting-conversation" {
			s.row.Compaction = nil
		}
		if text := strings.TrimSpace(cmp.Or(e.Text, stringContent(e.Content))); text != "" {
			d.append(s, child, e.UUID, proto.Item{Role: "system", Kind: proto.KindNotice, Text: text,
				Facets: &proto.ItemFacets{Native: &proto.NativeRef{Agent: "claude", Type: "system", Name: e.Subtype}}})
		} else {
			d.mark(child, e.Type, e.Subtype)
		}
	case "informational":
		if text := strings.TrimSpace(stringContent(e.Content)); text != "" {
			d.append(s, child, e.UUID, proto.Item{Role: "system", Kind: proto.KindNotice, Text: text,
				Facets: &proto.ItemFacets{Native: &proto.NativeRef{Agent: "claude", Type: "system", Name: e.Subtype}}})
		} else {
			d.mark(child, e.Type, e.Subtype)
		}
	case "task_started", "task_notification":
		d.task(child, e.UUID, e.nativeTask)
	case "task_progress", "task_updated":
		task := e.nativeTask
		task.Status = cmp.Or(task.Patch.Status, task.Status)
		d.updateTask(child, e.UUID, task, true)
	case "background_tasks_changed":
		d.inventory(e.Tasks)
	case "hook_started", "hook_response", "hook_progress", "files_persisted", "session_state", "session_state_changed", "elicitation_complete", "thinking_tokens":
		d.mark(child, e.Type, e.Subtype)
	default:
		return false, "unrecognized_system_subtype"
	}
	return true, ""
}

func stringContent(raw json.RawMessage) string {
	var text string
	if len(raw) == 0 || json.Unmarshal(raw, &text) != nil {
		return ""
	}
	return text
}

func (d *decoder) modelRefusal(child, native, subtype string, line []byte) {
	var fields struct {
		OriginalModel       string          `json:"original_model"`
		OriginalModelCamel  string          `json:"originalModel"`
		FallbackModel       string          `json:"fallback_model"`
		FallbackModelCamel  string          `json:"fallbackModel"`
		Category            string          `json:"api_refusal_category"`
		CategoryCamel       string          `json:"apiRefusalCategory"`
		Scope               string          `json:"scope"`
		Explanation         string          `json:"api_refusal_explanation"`
		ExplanationCamel    string          `json:"apiRefusalExplanation"`
		Content             json.RawMessage `json:"content"`
		RetractedUUIDs      []string        `json:"retracted_message_uuids"`
		RetractedUUIDsCamel []string        `json:"retractedMessageUuids"`
	}
	// Malformed or future fields keep the notice with whatever could be decoded.
	_ = json.Unmarshal(line, &fields)
	r := &proto.ModelRefusal{
		Subtype:       subtype,
		OriginalModel: cmp.Or(fields.OriginalModel, fields.OriginalModelCamel),
		FallbackModel: cmp.Or(fields.FallbackModel, fields.FallbackModelCamel),
		Category:      cmp.Or(fields.Category, fields.CategoryCamel),
		Scope:         fields.Scope,
		Explanation:   cmp.Or(fields.Explanation, fields.ExplanationCamel),
		Text:          stringContent(fields.Content),
	}
	s := d.s
	retracted := fields.RetractedUUIDs
	if len(retracted) == 0 {
		retracted = fields.RetractedUUIDsCamel
	}
	if subtype == "model_refusal_fallback" {
		delete(d.streams, child)
		if child == "" {
			d.lastAnswer = ""
		}
		d.delta(child, "answer", "")
		if child == "" && len(retracted) > 0 && d.retractMessages(s, retracted) && s.watches[""] {
			d.replay(s, "", 0, len(s.items[""]), true)
		}
		if child == "" && r.FallbackModel != "" && (r.Scope == "" || r.Scope == "session") {
			s.row.Model = r.FallbackModel
			s.row.ModelFallback = r
		}
	}
	d.append(s, child, native, proto.Item{
		Role:         "system",
		Kind:         proto.KindNotice,
		Text:         cmp.Or(r.Text, r.Explanation, r.Subtype),
		ModelRefusal: r,
		Facets: &proto.ItemFacets{
			Native: &proto.NativeRef{Agent: "claude", Type: "system", Name: subtype},
			Notice: &proto.NoticeFacet{Code: proto.NoticeCodeModelFallback, Severity: proto.NoticeSeverityWarning},
		},
	})
}

func (d *decoder) retractMessages(s *session, uuids []string) bool {
	drop := make(map[string]bool, len(uuids))
	for _, id := range uuids {
		if id != "" {
			drop[id] = true
		}
	}
	items := s.items[""]
	if len(drop) == 0 || !slices.ContainsFunc(items, func(it proto.Item) bool { return drop[s.nativeIDs[it.ID]] }) {
		return false
	}
	kept := make([]proto.Item, 0, len(items))
	nativeIDs := make(map[string]string, len(items))
	lastText := ""
	for _, it := range items {
		native := s.nativeIDs[it.ID]
		if drop[native] {
			continue
		}
		it.Seq = len(kept) + 1
		it.ID = strconv.Itoa(it.Seq)
		nativeIDs[it.ID] = native
		if it.Kind == proto.KindText && it.Text != "" {
			lastText = shortText(it.Text)
		}
		kept = append(kept, it)
	}
	s.items[""] = kept
	s.nativeIDs = nativeIDs
	s.row.LastText = lastText
	s.history = uuid()
	s.row.Rev++
	return true
}

func (d *decoder) modelFallback(child, native, subtype string, line []byte) {
	var fields struct {
		Trigger            string          `json:"trigger"`
		OriginalModel      string          `json:"original_model"`
		OriginalModelCamel string          `json:"originalModel"`
		FallbackModel      string          `json:"fallback_model"`
		FallbackModelCamel string          `json:"fallbackModel"`
		Content            json.RawMessage `json:"content"`
	}
	_ = json.Unmarshal(line, &fields)
	original := cmp.Or(fields.OriginalModel, fields.OriginalModelCamel)
	fallback := cmp.Or(fields.FallbackModel, fields.FallbackModelCamel)
	text := transcript.ModelFallbackText(stringContent(fields.Content), original, fallback, fields.Trigger)
	if child == "" && fallback != "" {
		d.s.row.Model = fallback
	}
	var args map[string]string
	if original != "" || fallback != "" || fields.Trigger != "" {
		args = map[string]string{}
		if original != "" {
			args["original_model"] = original
		}
		if fallback != "" {
			args["fallback_model"] = fallback
		}
		if fields.Trigger != "" {
			args["trigger"] = fields.Trigger
		}
	}
	d.append(d.s, child, native, proto.Item{
		Role: "system",
		Kind: proto.KindNotice,
		Text: text,
		Facets: &proto.ItemFacets{
			Native: &proto.NativeRef{Agent: "claude", Type: "system", Name: subtype},
			Notice: &proto.NoticeFacet{Code: proto.NoticeCodeModelFallback, Severity: proto.NoticeSeverityWarning, Args: args},
		},
	})
}

func (d *decoder) result(child string, e envelope) {
	s := d.s
	d.flush(child)
	if child == "" {
		s.row.Compaction = nil
	}
	nativeModel := s.row.Model
	model := nativeModel
	if child == "" && d.w != nil && d.w.limits.ID != "" {
		model = d.w.limits.ID
		s.row.Model = model
	}
	uses := make([]proto.TokenUsage, 0, len(e.ModelUsage))
	for _, id := range slices.Sorted(maps.Keys(e.ModelUsage)) {
		u := e.ModelUsage[id]
		uses = append(uses, usage{u.Input, u.Output, u.CacheRead, u.CacheWrite}.tokens(e.UUID, id))
	}
	if len(uses) == 0 && e.Usage != nil {
		uses = append(uses, e.Usage.tokens(e.UUID, model))
	}
	if child == "" {
		if !e.Error && !transcript.ClaudeInterruptDiagnostic(e.Result) {
			if d.lastAnswer != "" {
				e.Result = d.lastAnswer
			} else if strings.TrimSpace(e.Result) != "" {
				d.content("", e.UUID, "assistant", model, block{Type: "text", Text: e.Result}, nil)
			}
		}
		d.lastAnswer = ""
	}
	text := cmp.Or(strings.Join(e.Errors, "\n"), e.Result)
	interrupted := transcript.ClaudeInterruptDiagnostic(text)
	if interrupted {
		d.append(s, child, "", proto.Item{Role: "system", Kind: proto.KindNotice, Text: transcript.InterruptedNotice,
			Facets: &proto.ItemFacets{Notice: &proto.NoticeFacet{Code: proto.NoticeCodeInterrupted}}})
	}
	failed := e.Error && !interrupted
	item := proto.Item{Kind: proto.KindTurnDuration, Role: "system", Usage: uses,
		Facets: &proto.ItemFacets{Native: &proto.NativeRef{Agent: "claude", Type: "result", Name: e.Subtype}}}
	if e.Duration != nil && *e.Duration >= 0 {
		item.TurnDuration = &proto.TurnDuration{DurationMS: *e.Duration, Source: "claude", TurnID: s.turn}
	}
	if failed {
		d.notice(child, e.UUID, "result", proto.NoticeCodeAPIError, text, nil)
	}
	d.append(s, child, e.UUID, item)
	d.delta(child, "answer", "")
	if child != "" {
		return
	}
	s.native = s.native || !failed
	if s.launch.Fork && !failed {
		s.launch.ResumeID, s.launch.ResumeAt, s.launch.Fork = "", "", false
		s.pending = nil
	}
	window := 0
	if !failed && !interrupted {
		if reported := ModelUsageFor(nativeModel, e.ModelUsage).Window; reported > 0 {
			window = reported
			sample := ResultContextSample(s.row, nativeModel, int64(reported))
			if harness.ObserveContext(&s.row, harness.ContextPositionOf(s.row), sample) {
				window = int(contextpolicy.Native(s.row).UsableWindowTokens)
			}
		}
	}
	d.setContext(0, window, nil)
	for _, u := range uses {
		s.row.OutputTokens += int(max(u.Output, 0))
	}
	if failed {
		s.row.TurnError, s.row.TurnErrorCode = text, "claude_turn_failed"
		if kind, reset := transcript.GatewayErrorKind(text, d.cfg.Clock.Now()); kind != "" {
			s.row.TurnErrorKind = kind
			if !reset.IsZero() {
				t := reset.UTC()
				s.row.TurnErrorResetsAt = &t
			}
		}
	}
	d.finishTurn(s, d.bridge.FinishedTurn(e.Subtype, !failed && !interrupted))
	d.askContext(s, d.w)
	if s.modelResult != nil {
		select {
		case s.modelResult <- checkResult{OK: !failed, Model: model, Answer: e.Result, Error: strings.Join(e.Errors, "\n")}:
		default:
		}
	}
}

func (c *connection) finishTurn(s *session, status string) {
	end := c.terminal(s)
	s.resetTurn(status)
	if status == proto.StatusOffline {
		harness.EndWork(&s.row, c.cfg.Clock.Now().UTC())
	}
	if s.modelResult == nil && status != proto.StatusOffline {
		c.keepLogged(s.record())
	}
	if end.Turn > 0 {
		_ = c.peer.Notify(proto.EventTurnEnded, end)
	}
}

func (c *connection) terminal(s *session) proto.TerminalTurn {
	if s.modelResult != nil || s.turn == "" {
		return proto.TerminalTurn{}
	}
	return harness.EndTurn(&s.row, proto.LifecycleRef(s.transcript(), s.turn), s.liveTurn, c.cfg.Clock.Now(), true)
}

func (s *session) resetTurn(status string) {
	s.liveTurn = proto.LiveAnchor{}
	s.recovery = recoveryState{}
	s.activeTools = nil
	s.row.Activity, s.row.ActivityAt = "", nil
	s.row.SetStartPhase("")
	s.row.SetTurnPhase("", "")
	s.turn, s.row.Status = "", status
	s.setFacets(func(f *proto.SessionFacets) { f.Turn = nil })
}

func (s *session) setFacets(update func(*proto.SessionFacets)) {
	var f proto.SessionFacets
	if s.row.Facets != nil {
		f = *s.row.Facets
	}
	update(&f)
	s.row.Facets = &f
}

func (d *decoder) mark(child, kind, name string) {
	d.append(d.s, child, "", proto.Item{Role: "system", Kind: proto.KindNotice,
		Facets: &proto.ItemFacets{Native: &proto.NativeRef{Agent: "claude", Type: kind, Name: name}}})
}

func (d *decoder) notice(child, native, kind, code, text string, args map[string]string) {
	d.noticeWithSeverity(child, native, kind, code, proto.NoticeSeverityWarning, text, args)
}

func (d *decoder) noticeWithSeverity(child, native, kind, code, severity, text string, args map[string]string) {
	d.append(d.s, child, native, proto.Item{Role: "system", Kind: proto.KindNotice, Text: text,
		Facets: &proto.ItemFacets{Native: &proto.NativeRef{Agent: "claude", Type: kind},
			Notice: &proto.NoticeFacet{Code: code, Severity: severity, Args: args}}})
}
