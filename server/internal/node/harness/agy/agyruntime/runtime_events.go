package agyruntime

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// admissionWait bounds the RPC only. After it expires the original prompt
// remains reserved until native evidence determines its disposition.
const admissionWait = 1500 * time.Millisecond

// wakeQuiet is how long a turn stays open after its last model step's usage when no prompt's reply ends it: the
// CLI holds the prompt behind the agent's back (releaseTurn), or started the work on its own (releaseWake).
const wakeQuiet = 3 * time.Second

type generationState uint8

const (
	initialGeneration generationState = iota
	awaitingPlanner                   // a detached result awaits the session's next model step
	awaitingUsage                     // tool activity or text after an earlier model step's usage
	usageReported
)

// turn follows one prompt from its send to its reply, or the work the CLI does on its own (woke, wake.go).
type turn struct {
	n       *native
	cursor  *turnCursor // nil: the CLI started the work itself
	input   int64       // native step index of its user input; -1 until exported
	inputAt time.Time
	request acp.Request
	steer   bool // this prompt joined a running generation, even if it ended before export
	started bool
	rev     uint32

	segment  strings.Builder // reply text since the last tool call or thought
	open     bool
	warning  strings.Builder // a failure the CLI reports as reply text
	holding  bool
	hadTools bool
	thought  strings.Builder

	// agy answers a prompt at once when a newer one arrives but keeps
	// streaming its reply until the usage that ends the generation: the turn
	// drains until then, and the newer one starts after it ends.
	draining     bool
	closed       bool // the generation ended: updates go to the next turn
	startPending bool // the input is applied while an older turn still ends
	generation   generationState
	calls        map[string]bool // its latest model step's calls that are not over
	quiet        *time.Timer     // ends the turn once its reply has, while the CLI holds the prompt (releaseTurn), or a woke one (releaseWake)
	silent       *time.Timer     // a woke turn's end when it says nothing more (silentWake)
	source       *turnCursor     // prompt whose detached result this wake owns

	admitted chan struct{} // a reply or input observation for this prompt
	drained  chan struct{} // closes when a draining turn's generation ends
	done     chan struct{} // closes when the reply arrives
}

func newTurn(n *native, cursor *turnCursor) *turn {
	return &turn{n: n, cursor: cursor, input: -1, calls: make(map[string]bool), admitted: make(chan struct{}),
		drained: make(chan struct{}), done: make(chan struct{})}
}

func (t *turn) accepted() bool {
	select {
	case <-t.admitted:
		return true
	default:
		return false
	}
}

// Only the ACP reader and export observer admit a prompt, both under r.mu.
func (t *turn) admit() {
	if !t.accepted() {
		close(t.admitted)
	}
}

// drainWait bounds how long a released turn waits for its generation to end.
const drainWait = 2 * time.Minute

func (t *turn) seq() uint32 { return uint32(t.input + 1) }

// prompt sends input to the session's conversation and returns once the CLI
// has accepted it. The reply arrives on its own and ends the turn.
func (r *Runtime) prompt(ctx context.Context, before row, n *native, cursor *turnCursor, blocks []acp.ContentBlock) error {
	id := before.SessionID
	t := newTurn(n, cursor)
	r.mu.Lock()
	wake := r.wakes[id]
	t.steer = r.activePromptLocked(id, n) != nil || wake != nil && wake.n == n
	r.turns[id] = append(r.turns[id], t)
	r.mu.Unlock()
	replied := make(chan error, 1)
	go func() {
		defer n.used.Touch(time.Now()) // the turn's end, however it ends
		var finish func()
		err := r.promptAgain(id, n, t, func() error {
			return n.conn.CallObserved(r.ctx, acp.MethodSessionPrompt, acp.PromptRequest{SessionID: n.conversation, Prompt: blocks}, &t.request, func(raw json.RawMessage, err error) error {
				var resp acp.PromptResponse
				if err == nil {
					err = json.Unmarshal(raw, &resp)
				}
				finish, err = r.observePromptResult(id, t, resp, err)
				return err
			})
		})
		if err != nil {
			var refusal *acp.Error
			unwritten := errors.Is(err, acp.ErrUnwritten)
			if (unwritten || errors.As(err, &refusal) && deliveredNone(refusal)) && r.turnRefused(before, t) {
				close(t.done)
				if !unwritten {
					err = nativeSendFailure(err)
				}
				replied <- err
				return
			}
			if !t.accepted() {
				replied <- nativeSendFailure(err)
			}
			r.finishTurn(id, t, acp.PromptResponse{}, err)
			return
		}
		finish()
	}()
	go r.followInput(id, t)
	wait, cancel := context.WithTimeout(ctx, admissionWait)
	defer cancel()
	select {
	case err := <-replied:
		return err
	case <-t.admitted:
		return nil
	case <-wait.Done():
		return nativeSendFailure(wait.Err())
	}
}

// promptRetries are the pauses before a prompt goes again after a transient
// refusal. Together with the calls they stay well inside admissionWait.
var promptRetries = []time.Duration{50 * time.Millisecond, 100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond}

// promptAgain sends a prompt and sends it again while the CLI refuses it for
// a moment the owner cannot see: an approval Persona answers itself, or the
// end of a cancelled prompt. A refusal while the owner has a card of the
// session open, or past the retries, goes to the sender, which holds the input.
func (r *Runtime) promptAgain(id string, n *native, t *turn, send func() error) error {
	err := send()
	for _, pause := range promptRetries {
		refusal, waiting := transientRefusal(err)
		if refusal == nil || t.accepted() {
			return err
		}
		if waiting {
			r.mu.Lock()
			asking := r.hasPendingInteractionLocked(id)
			r.mu.Unlock()
			if asking {
				return err
			}
		}
		select {
		case <-time.After(pause):
		case <-n.conn.Done():
			return err
		case <-r.ctx.Done():
			return err
		}
		err = send()
	}
	return err
}

// followInput finds the prompt's user input in the conversation's export,
// whose step index numbers the turn as the transcript does.
func (r *Runtime) followInput(id string, t *turn) {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		if r.discoverInput(id, t) {
			return
		}
		select {
		case <-t.done:
			return
		case <-r.ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// inputPermission uses the native input actually consumed by this conversation.
// A tool can arrive between export and the input observer's next poll. Run the
// same observation for a single foreground prompt and fence the unlocked read
// against an interrupt or a different turn taking its place.
func (r *Runtime) inputPermission(id string) string {
	r.mu.Lock()
	s := r.sessions[id]
	if turns := r.turns[id]; !s.ActiveApplied && len(turns) == 1 && turns[0].cursor == s.ActiveTurn {
		t := turns[0]
		r.mu.Unlock()
		r.discoverInput(id, t)
		r.mu.Lock()
		s = r.sessions[id]
		if s.ActiveTurn != t.cursor {
			r.mu.Unlock()
			return ""
		}
	}
	defer r.mu.Unlock()
	if !running(s) || s.IsSubagent || s.Archived || s.ReadOnlyReason != "" || s.ActiveTurn == nil || !s.ActiveApplied {
		return ""
	}
	mode := s.ActiveTurn.PermissionMode
	if flight := r.pending[id]; flight != nil && (flight.cursor == nil || flight.cursor.PermissionMode != mode) {
		return ""
	}
	for _, next := range s.PendingInputs {
		if next.PermissionMode != mode {
			return ""
		}
	}
	return mode
}

func (r *Runtime) discoverInput(id string, t *turn) bool {
	r.mu.Lock()
	if t.input >= 0 {
		r.mu.Unlock()
		return true
	}
	earlier := r.sessions[id].Unexported
	floor, older := t.cursor.Before, true
	for _, other := range r.turns[id] {
		if other == t {
			older = false
			continue
		}
		if older && other.n == t.n && other.input < 0 {
			r.mu.Unlock()
			return false // inputs are exported in the order they were sent: the next one is that turn's
		}
		floor = max(floor, other.input)
	}
	r.mu.Unlock()
	index, at, ok := exportedInputAfter(r.dataFor(t.n.conversation), t.n.conversation, floor, earlier)
	if !ok {
		return false
	}
	r.applyInput(id, t, index, at)
	return true
}

// applyInput marks the turn's input as applied by the CLI and starts the
// turn the live reply is anchored to, once every older turn has ended.
func (r *Runtime) applyInput(id string, t *turn, index int64, at time.Time) {
	r.mu.Lock()
	if t.input >= 0 || !slices.Contains(r.turns[id], t) {
		r.mu.Unlock()
		return
	}
	if current := r.sessions[id]; len(current.Unexported) != 0 {
		current.Unexported = nil
		r.sessions[id] = current
	}
	t.input, t.inputAt = index, at
	t.admit()
	if seen, ok := r.watermarks[id]; !ok || index > seen {
		r.watermarks[id] = index
	}
	if r.olderTurnLocked(id, t) {
		t.startPending = true
	} else {
		r.startTurnLocked(id, t)
	}
	r.mu.Unlock()
	r.traceInput(t, "applied")
	if (t.cursor.ClientMessage != "" || t.steer) && r.cfg.Data != "" {
		ref := agy.Ref{Root: r.dataFor(t.n.conversation), Conversation: t.n.conversation}
		t.n.inputMu.Lock()
		err := ref.RecordClientInput(int(index), agy.ClientInput{At: at, ID: t.cursor.ClientMessage, Steer: t.steer})
		t.n.inputMu.Unlock()
		if err != nil {
			r.cfg.Logf("agy: save native input annotation: %v", err)
		}
	}
	r.publish()
}

func (r *Runtime) startTurnLocked(id string, t *turn) {
	t.startPending = false
	current := r.sessions[id]
	if !current.tracksInput(t.cursor) {
		return // interrupted while waiting for the export or an earlier turn
	}
	if current.ActiveTurn == t.cursor && !current.ActiveApplied {
		harness.BeginTurn((*proto.Session)(&current.sessionRow))
		current.ActiveApplied = true
		r.sessions[id] = current
	}
	// Only an applied input takes over a wake in progress. An unconsumed
	// result still needs a model step, even if the prompt is answered.
	if t.n.held.cursor != t.cursor {
		t.n.held = heldPrompt{}
	}
	if wake := r.wakes[id]; wake != nil && wake.n == t.n && wake.generation != awaitingPlanner {
		t.calls, t.generation = wake.calls, wake.generation
		for callID := range t.calls {
			if call := r.liveLocked(id).calls[callID]; call != nil {
				call.owner = t.cursor
			}
		}
		r.dropWakeLocked(id)
	}
	t.started = true
	r.inputOutcome(id, t.cursor, false)
	seq := t.seq()
	_ = r.peer.Notify(proto.EventTurnStarted, proto.TurnBoundary{SessionID: id, Turn: seq, InputSeq: seq, ClientMessageID: t.cursor.ClientMessage})
	// A buffered segment can have ended before the transcript exposed this input.
	if t.open && t.segment.Len() > 0 {
		r.publishSegmentLocked(id, t)
	}
}

func (r *Runtime) publishSegmentLocked(id string, t *turn) {
	if !t.started {
		return
	}
	t.rev++
	seq := t.seq()
	_ = r.peer.Notify("session.delta", proto.SessionTextDelta{SessionID: id, Text: textfmt.LiveReply(t.segment.String()), LiveAnchor: proto.LiveAnchor{Turn: seq, InputSeq: seq, Rev: t.rev}})
}

// closeSegmentLocked ends the reply text written since the last tool call or
// thought. The CLI exports a finished segment with its model step, so a
// published one leaves the live stream at once: its transcript item replaces
// it, and nothing else may keep or replay it as the reply still being written.
func (r *Runtime) closeSegmentLocked(id string, t *turn) {
	if t.open && t.started && t.segment.Len() > 0 {
		t.rev++
		seq := t.seq()
		_ = r.peer.Notify("session.delta", proto.SessionTextDelta{SessionID: id, LiveAnchor: proto.LiveAnchor{Turn: seq, InputSeq: seq, Rev: t.rev}})
	}
	t.open = false
}

// startPendingLocked starts the turns whose input was applied while an
// older turn was still ending.
func (r *Runtime) startPendingLocked(id string) {
	for _, next := range r.turns[id] {
		if next.startPending && !r.olderTurnLocked(id, next) {
			r.startTurnLocked(id, next)
		}
	}
}

// olderTurnLocked reports a turn sent before t on t's server that has not ended.
func (r *Runtime) olderTurnLocked(id string, t *turn) bool {
	for _, other := range r.turns[id] {
		if other == t {
			return false
		}
		if other.n == t.n {
			return true
		}
	}
	return false
}

// admitSteerLocked matches the release of an ACP prompt to its immediate
// successor. A held prompt can outlive its foreground turn and precede the
// first remaining turn. A refused attempt has no written request ID.
func (r *Runtime) admitSteerLocked(id string, prior *turn) bool {
	s := r.sessions[id]
	if r.natives[id] != prior.n || !s.tracksInput(prior.cursor) && prior.n.held.cursor != prior.cursor {
		return false // detached server or an interrupt withdrew the predecessor
	}
	turns := r.turns[id]
	next := slices.Index(turns, prior) + 1
	if next == len(turns) {
		return false
	}
	t := turns[next]
	if t.n != prior.n || !t.steer || t.request.ID() == "" || !s.tracksInput(t.cursor) {
		return false
	}
	t.admit()
	return true
}

// observePromptResult transfers ownership of the notification stream in ACP
// frame order. An early result can include usage from previous model steps.
func (r *Runtime) observePromptResult(id string, t *turn, resp acp.PromptResponse, err error) (func(), error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	// Only streaming ownership depends on outstanding usage. Admission
	// needs the native release, and application still needs input export.
	finished := err == nil && r.bridge.IsFinishSignal(resp.StopReason)
	steered := finished && !t.holding && r.admitSteerLocked(id, t)
	if t.closed {
		// A later chunk cannot make this frame the end of a reply that had not started.
		return r.heldPromptResultLocked(id, t, resp, err), nil
	}
	if err != nil {
		return nil, err // promptAgain owns refusals until the send is decided
	}
	t.admit()
	unsettled := t.generation == awaitingUsage || (t.generation == initialGeneration && resp.Usage == nil)
	if unsettled && steered {
		t.draining = true
		return func() {
			select {
			case <-t.drained:
			case <-t.n.conn.Done():
			case <-time.After(drainWait):
			}
			r.finishTurn(id, t, resp, nil)
		}, nil
	}
	t.closed = true
	// A later wake can start children while finishTurn reads history.
	// Apply this frame's terminal evidence before reading another frame.
	if work := r.live[id]; work != nil && r.natives[id] == t.n {
		before, now := work.seq, time.Now().UTC()
		if finished {
			work.background(now, t.cursor)
		}
		if r.activePromptLocked(id, t.n) == nil {
			work.endChildren(now, work.childIDs(), resp.StopReason == acp.StopCancelled)
		}
		if work.seq != before {
			current := r.sessions[id]
			r.applyWorkLocked(&current, work)
			r.sessions[id] = current
		}
	}
	return func() { r.finishTurn(id, t, resp, nil) }, nil
}

// The next ACP frame can finish a command before finishTurn reads history.
// Its background status must already reflect the end of the prompt.
func (r *Runtime) detachCommandsLocked(current *row, t *turn, now time.Time) bool {
	work := r.live[current.SessionID]
	if work == nil || !work.background(now, t.cursor) {
		return false
	}
	r.applyWorkLocked(current, work)
	return true
}

// observeGenerationText follows the model as it writes or thinks: the calls of its step before are behind it now.
func (t *turn) observeGenerationText() {
	clear(t.calls)
	if t.generation == usageReported {
		t.generation = awaitingUsage
	}
}

// callPhase is the phase after a tool update. The calls of a model step run side by side, and the agent waits until the
// last is over. One that still runs as the next step begins was left behind.
func (t *turn) callPhase(u acp.SessionUpdate) string {
	if u.Kind == acp.UpdateToolCall && t.generation != awaitingUsage {
		clear(t.calls)
	}
	switch u.Status {
	case acp.ToolPending, acp.ToolInProgress:
		t.calls[u.ToolCallID] = true
	case acp.ToolCompleted, acp.ToolFailed:
		delete(t.calls, u.ToolCallID)
	}
	if len(t.calls) != 0 {
		return proto.TurnPhaseExecuting
	}
	return proto.TurnPhaseThinking
}

func (r *Runtime) activePromptLocked(id string, n *native) *turn {
	for _, t := range r.turns[id] {
		if t.n == n && !t.closed {
			return t
		}
	}
	return nil
}

// A wake keeps its in-flight calls until the prompt takes it over. Before
// input export, earlier work also cannot acknowledge the newer input.
func (r *Runtime) belongsToPromptLocked(id string, t *turn, callID string) bool {
	w := r.wakes[id]
	if w != nil && w.calls[callID] {
		return false
	}
	if t.input >= 0 {
		return true
	}
	if work := r.live[id]; work != nil {
		if call := work.calls[callID]; call != nil {
			return call.owner == t.cursor
		}
	}
	return w == nil || w.source == t.cursor
}

// observe applies one session update. It runs on the connection's reader in
// arrival order and does not wait on the network.
func (r *Runtime) observe(n *native, note acp.SessionNotification) {
	if note.SessionID != "" && note.SessionID != n.conversation {
		if !n.forkedHere(note.SessionID) {
			r.reportUnhandled(n.id, []UnhandledEvent{{Event: acp.MethodSessionUpdate, Reason: "other_session"}})
		}
		return
	}
	u := note.Update
	var child string
	var block acp.ContentBlock
	planner := false
	switch u.Kind {
	case acp.UpdateCommands:
		r.updateCommands(n, u.AvailableCommands)
		return
	case acp.UpdateAgentChunk, acp.UpdateThoughtChunk:
		var ok bool
		block, ok = u.Chunk()
		if !ok || block.Type != "text" {
			return
		}
		planner = true
	case acp.UpdateToolCall, acp.UpdateToolCallUpdate:
		child = childConversation(u.ToolCallID)
		planner = u.Kind == acp.UpdateToolCall
	}
	var snapshot agy.ContextSnapshot
	if u.Kind == acp.UpdateUsage && r.cfg.ContextHistory != nil {
		snapshot = r.cfg.ContextHistory(n.conversation)
	}
	id := n.id
	now := time.Now().UTC()
	r.mu.Lock()
	if n.reaped {
		r.mu.Unlock()
		return
	}
	t := r.activePromptLocked(id, n)
	current := r.sessions[id]
	before := current
	changed, live := false, false
	var unhandled []UnhandledEvent
	// Cancellation withdraws the input before the server stops streaming.
	// Usage still closes a draining generation.
	if t != nil && !current.tracksInput(t.cursor) && u.Kind != acp.UpdateUsage {
		r.mu.Unlock()
		return
	}
	var res toolUpdateResult
	if child != "" {
		// Forwarded calls update only the child. They cannot split a reply or advance a wake.
		t = nil
		res.changed, res.liveChanged = r.liveLocked(id).childTool(child, u, now)
	} else {
		if t != nil && !r.belongsToPromptLocked(id, t, u.ToolCallID) {
			t = nil
		}
		var owner *turnCursor
		if t != nil {
			owner = t.cursor
		}
		if u.Kind == acp.UpdateToolCall || u.Kind == acp.UpdateToolCallUpdate {
			res = r.liveLocked(id).tool(u, now, owner)
		}
		// Only the next model step can consume a detached result.
		prior := cmp.Or(t, r.wakes[id])
		continuing := u.Kind == acp.UpdateAgentChunk && prior != nil && prior.open
		t = r.wakeLocked(&current, n, t, res.wake, planner && !continuing)
	}
	if t != nil && t.quiet != nil && (planner || res.wake != nil && t.cursor == nil) {
		t.quiet.Stop()
		t.quiet = nil
	}
	switch u.Kind {
	case acp.UpdateAgentChunk:
		if t == nil {
			break
		}
		t.observeGenerationText()
		if !t.open {
			t.segment.Reset()
			t.open = true
		}
		if t.segment.Len() == 0 && !t.holding && strings.HasPrefix(strings.TrimLeft(block.Text, "\n"), "⚠") {
			t.holding = true
		}
		if t.holding {
			t.warning.WriteString(block.Text)
			if t.cursor == nil {
				t.quiet = time.AfterFunc(wakeQuiet, func() { r.releaseWake(id, t) }) // no prompt's reply says it failed
			}
			break
		}
		t.segment.WriteString(block.Text)
		if current.Activity != "" || current.ActivityAt != nil {
			current.Activity, current.ActivityAt = "", nil
			live = true
		}
		live = current.SetTurnPhase(proto.TurnPhaseResponding, "") || live
		if work := r.liveLocked(id); work != nil {
			work.clearRunning()
			if work.background(now, nil) {
				r.applyWorkLocked(&current, work)
				changed = true
			}
		}
		r.publishSegmentLocked(id, t)
		if current.TurnErrorCode != "" {
			current.TurnErrorCode, current.TurnError, current.TurnErrorKind = "", "", ""
			changed = true
		}
	case acp.UpdateThoughtChunk:
		if t == nil {
			break
		}
		t.observeGenerationText()
		r.closeSegmentLocked(id, t)
		t.thought.WriteString(block.Text)
		if t.thought.Len() > 8192 {
			tail := t.thought.String()
			t.thought.Reset()
			t.thought.WriteString(strings.ToValidUTF8(tail[len(tail)-4096:], ""))
		}
		live = current.SetTurnPhase(proto.TurnPhaseThinking, textfmt.Clip(textfmt.OneLine(lastParagraph(t.thought.String())), 180)) || live
	case acp.UpdateToolCall, acp.UpdateToolCallUpdate:
		if t != nil {
			if w := r.wakes[id]; w == nil || w.generation != awaitingPlanner {
				r.closeSegmentLocked(id, t)
			}
			t.hadTools = true
			live = current.SetTurnPhase(t.callPhase(u), "") || live
			if t.generation != awaitingPlanner {
				t.generation = awaitingUsage
			}
		}
		if res.activitySet && (current.Activity != res.activity || current.ActivityAt == nil || !current.ActivityAt.Equal(res.activityAt)) {
			current.Activity = res.activity
			at := res.activityAt
			current.ActivityAt = &at
			live = true
		}
		if res.changed || res.liveChanged {
			r.applyWorkLocked(&current, r.live[id])
			changed, live = res.changed, true
		}
		if child != "" || u.Name == "invoke_subagent" {
			if current.ForkHistory != forkInvokedSubagents {
				current.ForkHistory = forkInvokedSubagents
				changed = true
			}
		}
	case acp.UpdateUsage:
		if r.natives[id] == n && current.SessionID != "" && (t == nil || !t.draining) {
			live = applyContextHistoryLocked(&current, n, snapshot) || live
			setNativeContext(&current, n)
			row := (*proto.Session)(&current.sessionRow)
			sample := contextUsageSample(*row, u.Size)
			if n.contextCycles == 0 && u.Used >= 0 {
				sample.Basis, sample.UsedTokens = contextpolicy.BasisNativeUsage, proto.Int64(u.Used)
			}
			if sample.UsedTokens != nil || u.Size > 0 {
				live = harness.ObserveContext(row, harness.ContextPositionOf(*row), sample) || live
			}
		}
		if t != nil {
			changed = r.observeUsageLocked(&current, t, now)
		}
		if u.Used >= 0 && current.ContextTokens != proto.Tokens32(int(u.Used)) {
			current.ContextTokens = proto.Tokens32(int(u.Used))
			live = true
		}
		if u.Size > 0 && current.ContextWindow != proto.Tokens32(int(u.Size)) {
			current.ContextWindow = proto.Tokens32(int(u.Size))
			var facets proto.SessionFacets
			if current.Facets != nil {
				facets = *current.Facets
			}
			facets.ContextTelemetry = &proto.ContextTelemetry{ContextWindow: u.Size}
			current.Facets = &facets
			live = true
		}
	case acp.UpdateSessionInfo:
		if u.Title != nil && strings.TrimSpace(*u.Title) != "" && current.TitleSource != proto.TitleSourceManual && current.Title != strings.TrimSpace(*u.Title) {
			current.Title = strings.TrimSpace(*u.Title)
			changed = true
		}
	case acp.UpdateCurrentMode:
		n.mu.Lock()
		n.mode = u.CurrentModeID
		n.mu.Unlock()
	case acp.UpdateConfigOptions, acp.UpdatePlan, acp.UpdateUserChunk:
		// Plans and replayed input are in the transcript.
	default:
		unhandled = append(unhandled, UnhandledEvent{Event: acp.MethodSessionUpdate, StepType: u.Kind, Reason: "unknown_update"})
	}
	if t != nil && t.cursor == current.ActiveTurn && current.Status != proto.StatusWorking && current.Status != proto.StatusBlocked {
		current.Status = proto.StatusWorking
		changed = true
	}
	if running(current) {
		status := proto.StatusWorking
		if r.hasPendingInteractionLocked(id) {
			status = proto.StatusBlocked
		}
		if current.Status != status {
			current.Status = status
			changed = true
		}
	}
	if changed && current.ForkHistory == forkEmpty && t != nil && t.segment.Len() > 0 {
		current.ForkHistory = forkHasReply
	}
	if changed {
		current.UpdatedAt = now
		if err := r.persistLocked(current); err != nil {
			r.cfg.Logf("agy: save observed turn: %v", err)
			r.sessions[id] = current
		}
	} else if live || before.ForkHistory != current.ForkHistory {
		r.sessions[id] = current
	}
	r.mu.Unlock()
	if workReceipt := res.receipt; workReceipt.WorkReceipt != nil {
		ref := agy.Ref{Root: r.dataFor(n.conversation), Conversation: n.conversation}
		if err := ref.RecordWorkReceipt(workReceipt); err != nil {
			r.cfg.Logf("agy: save native work receipt: %v", err)
		}
	}
	r.reportUnhandled(id, unhandled)
	if changed || live {
		r.publish()
	}
}

// observeUsageLocked closes the reported model step. Usage alone does not
// prove a new step began after a detached result.
func (r *Runtime) observeUsageLocked(current *row, t *turn, now time.Time) bool {
	id := current.SessionID
	answered := t.open && !t.holding
	r.closeSegmentLocked(id, t)
	if t.generation == awaitingPlanner {
		return false
	}
	t.generation = usageReported
	switch {
	case t.draining:
		t.draining, t.closed = false, true
		close(t.drained)
		return r.detachCommandsLocked(current, t, now)
	case t.quiet != nil:
	case t.cursor == nil: // needs no words: the step is over, and what runs on is looked at then
		quiet := wakeQuiet
		if !answered {
			quiet = wakeThinking
		}
		t.quiet = time.AfterFunc(quiet, func() { r.releaseWake(id, t) })
	case answered && r.holdsPromptLocked(id):
		t.quiet = time.AfterFunc(wakeQuiet, func() { r.releaseTurn(id, t) })
	}
	return false
}

// releaseTurn ends the foreground reply while the CLI holds its prompt for
// background work. The native result still owns child completion.
func (r *Runtime) releaseTurn(id string, t *turn) {
	r.mu.Lock()
	over := t.quiet != nil && !t.closed && r.holdsPromptLocked(id) && !r.hasPendingInteractionLocked(id)
	t.quiet = nil
	if over {
		t.closed = true
		t.n.held = heldPrompt{cursor: t.cursor}
	}
	r.mu.Unlock()
	if over {
		r.finishTurn(id, t, acp.PromptResponse{StopReason: agyEngine.Lifecycle.FinishSignal}, nil)
	}
}

func unobservedTurn() *turnFailure {
	return &turnFailure{Code: turnUnobserved, Kind: proto.TurnErrorTransient, Message: i18n.T(i18n.Default, "rpc-errors.agy_turn_unobserved")}
}

// finishTurn applies a prompt's reply: the turn ends, a failure the CLI
// reported is recorded, and the next accepted input becomes the active turn.
func (r *Runtime) finishTurn(id string, t *turn, resp acp.PromptResponse, err error) {
	r.discoverInput(id, t)
	var snapshot agy.ContextSnapshot
	if r.cfg.ContextHistory != nil {
		snapshot = r.cfg.ContextHistory(t.n.conversation)
	}
	now := time.Now().UTC()
	r.mu.Lock()
	if !slices.Contains(r.turns[id], t) { // released before the prompt's reply
		r.mu.Unlock()
		return
	}
	defer close(t.done)
	r.turns[id] = slices.DeleteFunc(r.turns[id], func(other *turn) bool { return other == t })
	current := r.sessions[id]
	before := current
	if r.natives[id] == t.n {
		applyContextHistoryLocked(&current, t.n, snapshot)
	}
	cancelled := resp.StopReason == acp.StopCancelled
	var failure *turnFailure
	switch {
	case errors.Is(err, acp.ErrClosed):
		failure = unobservedTurn()
	case err != nil:
		f := classifyTurnFailure(firstDiagnosticLine(err.Error()), sanitizeDiagnosticLines(err.Error()))
		failure = &f
	case t.holding && !cancelled && (resp.Usage == nil || (t.hadTools && t.generation == awaitingUsage) || isHeldCLIWarningFailure(t.warning.String())):
		text := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(t.warning.String()), "⚠"))
		f := classifyTurnFailure(firstDiagnosticLine(text), sanitizeDiagnosticLines(text))
		failure = &f
	case t.holding:
		// Reply text that only looked like a failure notice.
		t.segment.WriteString(t.warning.String())
		r.publishSegmentLocked(id, t)
	}
	retired := r.retireInputLocked(&current, t.cursor)
	foregroundDone := before.ActiveTurn != current.ActiveTurn
	// Other prompts and wakes still own their commands.
	workChanged := false
	settle := r.wakes[id] == nil && len(r.turns[id]) == 0
	if settle {
		work := r.liveLocked(id)
		workChanged = work.settle(now, cancelled || errors.Is(err, acp.ErrClosed))
		if workChanged {
			r.applyWorkLocked(&current, work)
		}
	}
	if failure != nil && before.ActiveTurn == t.cursor {
		current.TurnErrorCode, current.TurnErrorKind, current.TurnError = failure.Code, failure.Kind, failure.Message
	}
	if t.segment.Len() > 0 && current.ForkHistory == forkEmpty {
		current.ForkHistory = forkHasReply
	}
	var end proto.TerminalTurn
	// A prompt result may precede (or never have) an exported input.
	// Retain the native completion without inventing a transcript position.
	var refusal *acp.Error
	if err == nil || t.accepted() && errors.As(err, &refusal) {
		native := proto.LifecycleRef(t.n.contextGeneration, t.request.ID())
		input := proto.LiveAnchor{ClientMessageID: t.cursor.ClientMessage}
		if t.input >= 0 {
			native = proto.LifecycleRef(t.n.conversation, strconv.FormatInt(t.input, 10))
			input.Turn = t.seq()
		} else if failure == nil && !cancelled {
			current.Unexported = append(slices.Clip(current.Unexported), t.cursor.Before)
		}
		// A reservation still being refused cannot inherit the foreground.
		// Applied or natively admitted successors own their own end.
		successor := slices.ContainsFunc(r.turns[id], func(next *turn) bool { return next.cursor == current.ActiveTurn && next.accepted() })
		closed := foregroundDone && !successor && r.wakes[id] == nil || cancelled && current.TurnInterrupted && settle
		end = harness.EndTurn((*proto.Session)(&current.sessionRow), native, input, now, closed)
	}
	if end.Cursor != 0 || retired || workChanged || failure != nil || before.ForkHistory != current.ForkHistory {
		current.UpdatedAt = now
		if err := r.persistLocked(current); err != nil {
			r.cfg.Logf("agy: save finished turn: %v", err)
			r.sessions[id] = current
		}
	}
	started := t.started
	if started {
		seq := t.seq()
		_ = r.peer.Notify("session.delta", proto.SessionTextDelta{SessionID: id, LiveAnchor: proto.LiveAnchor{Turn: seq, InputSeq: seq, Rev: t.rev + 1}})
	}
	if end.Turn > 0 {
		_ = r.peer.Notify(proto.EventTurnEnded, end)
	}
	r.startPendingLocked(id)
	r.mu.Unlock()
	if end.Cursor != 0 {
		if err := r.syncState(); err != nil {
			r.cfg.Logf("agy: persist turn receipt: %v", err)
		}
	}
	if retired {
		r.traceInput(t, "completed")
	}
	if foregroundDone && settle {
		r.closeTurnInteractions(id)
	}
	// The CLI stores the input before constructing its executor, even when
	// the export omits both the input and the failure. Never replay its blocks.
	// Only a tracked Main input can initiate recovery. The continuation has no
	// client message ID, so another lookup failure ends the attempt.
	if foregroundDone && settle && current.Main && current.TurnErrorCode == modelCatalogUnavailable &&
		t.cursor.ClientMessage != "" && !t.hadTools && !t.steer && resp.Usage == nil && r.bridge.IsFinishSignal(resp.StopReason) {
		r.continueAfterCatalogFailure(current, t.n)
	}
	r.publish()
	if started && r.cfg.OnTurnCompleted != nil &&
		((failure == nil && !cancelled) || (failure != nil && failure.Kind == proto.TurnErrorUsageLimit)) {
		r.cfg.OnTurnCompleted(r.ctx, current.Launcher)
	}
}

// childConversation is the subagent conversation a forwarded tool call runs
// in: the CLI prefixes a child's tool call IDs with its conversation ID.
func childConversation(toolCallID string) string {
	child, _, found := strings.Cut(toolCallID, ":")
	if !found || !isUUID(child) {
		return ""
	}
	return child
}

func lastParagraph(text string) string {
	text = strings.TrimSpace(text)
	if i := strings.LastIndex(text, "\n\n"); i >= 0 {
		return text[i+2:]
	}
	return text
}

func hasRuntimeWork(s row) bool {
	return len(s.Background) != 0 || s.Facets != nil && len(s.Facets.Timers) != 0 || slices.ContainsFunc(s.Subagents, func(child proto.Subagent) bool { return child.Running })
}

// settleOrphanedTurns ends turns no server survived to finish: servers stop
// with the controller.
func (r *Runtime) settleOrphanedTurns() {
	r.mu.Lock()
	var ended []string
	for id, s := range r.sessions {
		if s.Archived || !unfinished(s) {
			continue
		}
		s.clearForeground()
		s.Background, s.BackgroundWorking, s.Subagents = nil, false, nil
		failure := unobservedTurn()
		s.TurnErrorCode, s.TurnError, s.TurnErrorKind = failure.Code, failure.Message, failure.Kind
		s.UpdatedAt = time.Now().UTC()
		r.sessions[id] = s
		ended = append(ended, id)
	}
	if len(ended) != 0 {
		if err := r.saveInventoryLocked(); err != nil {
			r.cfg.Logf("agy: save orphaned turns: %v", err)
		}
	}
	r.mu.Unlock()
}

// Refresh the existing host bindings before advertising the inventory on a new attachment.
func (r *Runtime) refreshBindingsAndPublish(ctx context.Context) {
	if r.cfg.RefreshBinding != nil {
		r.mu.Lock()
		var natives []*native
		for id, session := range r.sessions {
			if n := r.natives[id]; session.StartedByPersona && !session.IsSubagent && n != nil {
				natives = append(natives, n)
			}
		}
		r.mu.Unlock()
		for _, n := range natives {
			probe, cancel := context.WithTimeout(ctx, 3*time.Second)
			err := r.refreshBinding(probe, n)
			cancel()
			if err != nil {
				r.cfg.Logf("agy: surviving host binding refresh pending")
			}
		}
	}
	r.refreshAndPublish(ctx)
}

func (r *Runtime) traceInput(t *turn, phase string) {
	if r.cfg.Logf != nil && t.cursor.ClientMessage != "" && !t.cursor.SentAt.IsZero() {
		r.cfg.Logf("send_timing trace=%s generation=%s phase=%s attempt=1 elapsed_ms=%d", proto.SendTraceID(t.cursor.ClientMessage),
			proto.SendTraceID(r.cfg.Instance), phase, time.Since(t.cursor.SentAt).Milliseconds())
	}
}

// Native exports are ordered, but can arrive after the corresponding ACP
// replies. Consume the completed prompts' slots first. The two export files
// can overlap and a step index belongs to exactly one prompt.
func exportedInputAfter(data, conversation string, floor int64, earlier []int64) (int64, time.Time, bool) {
	if data == "" || !isUUID(conversation) {
		return 0, time.Time{}, false
	}
	var inputs []exportedStep
	for _, name := range []string{"transcript.jsonl", "transcript_full.jsonl"} {
		for _, step := range tailSteps(transcriptPath(data, conversation, name)) {
			if agy.StepType(step.kind) == "USER_INPUT" {
				inputs = append(inputs, step)
			}
		}
	}
	slices.SortFunc(inputs, func(a, b exportedStep) int { return cmp.Compare(a.index, b.index) })
	after := int64(-1)
	for _, step := range inputs {
		if len(earlier) > 0 {
			if step.index > max(earlier[0], after) {
				after = step.index
				earlier = earlier[1:]
			}
			continue
		}
		if step.index > max(floor, after) {
			return step.index, step.at, true
		}
	}
	return 0, time.Time{}, false
}

// An available command update replaces the menu without marking the conversation active.
func (r *Runtime) updateCommands(n *native, raw json.RawMessage) {
	var commands []struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Input       *struct {
			Hint string `json:"hint"`
		} `json:"input"`
	}
	if json.Unmarshal(raw, &commands) != nil || commands == nil {
		r.reportUnhandled(n.id, []UnhandledEvent{{Event: acp.MethodSessionUpdate, Reason: "malformed_commands"}})
		return
	}
	rows := make([]proto.SlashCommand, 0, len(commands))
	for _, cmd := range commands {
		row := proto.SlashCommand{Name: cmd.Name, Description: cmd.Description, Source: proto.SlashCustom, Execution: proto.SlashExecutionPrompt}
		if cmd.Input != nil {
			row.ArgumentHint = cmd.Input.Hint
		}
		rows = append(rows, row)
	}

	r.mu.Lock()
	n.commands = rows
	r.mu.Unlock()
}
