package rollover

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

var errTrailingJSON = errors.New("unexpected trailing JSON data")

type wallClock struct{}

func (wallClock) Now() time.Time { return time.Now().UTC() }

func newBytesReader(b []byte) *bytes.Reader { return bytes.NewReader(b) }

// Domain owns native main-conversation rollover state, deferred cutover, watermark replay,
// and the context watermark that starts an automatic one.
type Domain struct {
	store    AttemptStore
	revision int64
	host     Host
	clock    Clock
	logf     func(string, ...any)

	mu                sync.Mutex
	pending           *PendingRollover
	briefTimer        *time.Timer
	observedSession   string
	observedMachine   string
	observedEpoch     int64
	observedNative    contextpolicy.NativeIdentity
	lastRolloverAt    time.Time
	lastHardTriggerAt time.Time
	putOffAt          time.Time // when a turn under way last refused the brief of an automatic one
	lastCutoverError  string
	lastCutoverFrom   string
	lastCutoverTo     string
	rolloverCount     int
	observedTurns     int
	crossing          ContextUsage
	cutoverTargets    map[string]string // oldSessionID -> newSessionID for late-routing callers
}

// New constructs a rollover Domain with injected dependencies and normalized defaults.
func New(deps Dependencies) *Domain {
	clk := deps.Clock
	if clk == nil {
		clk = wallClock{}
	}
	logf := deps.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	d := &Domain{
		store:          deps.Store,
		host:           deps.Host,
		clock:          clk,
		logf:           logf,
		cutoverTargets: make(map[string]string),
	}
	d.restore()
	return d
}

func (d *Domain) now() time.Time { return d.clock.Now().UTC() }

// State returns a thread-safe snapshot of the domain's runtime state.
func (d *Domain) State() RolloverState {
	d.mu.Lock()
	defer d.mu.Unlock()
	st := RolloverState{
		LastRolloverAt:    d.lastRolloverAt,
		LastHardTriggerAt: d.lastHardTriggerAt,
		LastCutoverError:  d.lastCutoverError,
		LastCutoverFrom:   d.lastCutoverFrom,
		LastCutoverTo:     d.lastCutoverTo,
		RolloverCount:     d.rolloverCount,
		ObservedTurns:     d.observedTurns,
	}
	if d.pending != nil {
		cp := *d.pending
		st.Pending = &cp
	}
	return st
}

// HandleTool decodes and executes an MCP session_rollover call from the main conversation.
func (d *Domain) HandleTool(ctx context.Context, machine, sessionID string, args json.RawMessage) (string, error) {
	var req Request
	if err := unmarshalStrict(args, &req); err != nil {
		return "", fmt.Errorf("session_rollover: invalid arguments: %w", err)
	}
	ack, err := d.RequestRollover(ctx, machine, sessionID, req)
	if err != nil {
		return "", err
	}
	if ack.Auto {
		return `Handoff received. Reply with a single short confirmation line (for example "Handoff saved.") and end this turn now.`, nil
	}
	return fmt.Sprintf("Rollover %s runs at the end of this turn. Finish answering the user normally; decisions and task changes you still make in this turn are carried over.", ack.RolloverID), nil
}

// RequestRollover takes the conversation's brief and arms a cutover for the end of its turn, which it never
// interrupts: the brief of a rollover of its own asking, past the cooldown, or the one an automatic rollover waits for.
func (d *Domain) RequestRollover(ctx context.Context, machine, sessionID string, req Request) (RolloverAck, error) {
	if d == nil || d.host == nil {
		return RolloverAck{}, errors.New("session_rollover: rollover host is unavailable")
	}
	if req.HandoffBrief.Empty() && strings.TrimSpace(req.Reason) == "" {
		return RolloverAck{}, errors.New("session_rollover: provide at least one handoff field (active_tasks_summary, user_decisions_verbatim, non_negotiable_rules, waiting_for_user, notes) or reason")
	}
	if n := req.HandoffBrief.Size(); n > BriefBytes {
		req.HandoffBrief = req.HandoffBrief.Within(BriefBytes)
		d.logf("assistant: rollover: brief of %d bytes cut to %d", n, req.HandoffBrief.Size())
	}
	target, ok := d.host.MainSession(ctx)
	if !ok || !sameTarget(target, machine, sessionID) {
		return RolloverAck{}, errors.New("session_rollover: only the active main conversation may roll over")
	}

	now := d.now()
	d.mu.Lock()
	if d.pending != nil && (d.pending.CuttingOver || d.pending.saving) {
		d.mu.Unlock()
		return RolloverAck{}, errors.New("session_rollover: cutover is already in progress")
	}
	d.observeEpochLocked(target)
	if p := d.pending; p != nil && p.Auto {
		defer d.mu.Unlock()
		if req.HandoffBrief.Empty() {
			return RolloverAck{}, errors.New("session_rollover: the brief is empty; fill active_tasks_summary or notes at least")
		}
		if p.PreviousSessionID != sessionID || p.MachineID != target.MachineID || p.Epoch != target.Epoch {
			return RolloverAck{}, errors.New("session_rollover: no brief is asked of this conversation now")
		}
		// Acknowledge only after the brief can survive replacement. Keep the
		// idle path out of this write, including when a late brief is revised.
		p.saving = true
		next := *p
		next.Brief = req.HandoffBrief
		d.mu.Unlock()
		err := d.save(ctx, next)
		d.mu.Lock()
		p.saving = false
		if err != nil {
			return RolloverAck{}, err
		}
		if d.pending != p {
			return RolloverAck{}, errors.New("session_rollover: main changed while saving the brief")
		}
		d.stopBriefTimerLocked()
		p.Brief = next.Brief
		return RolloverAck{RolloverID: p.ID, PreviousSessionID: sessionID, Auto: true}, nil
	}
	if !req.Force && !d.lastRolloverAt.IsZero() && now.Sub(d.lastRolloverAt) < cooldown {
		rem := (cooldown - now.Sub(d.lastRolloverAt)).Round(time.Second)
		d.mu.Unlock()
		return RolloverAck{}, fmt.Errorf("session_rollover: cooldown active (%s remaining); set force=true to override", rem)
	}
	d.mu.Unlock()

	tail, err := d.host.ReadTailItems(ctx, target.MachineID, target.SessionID) // outside the lock: a node call
	if err != nil {
		return RolloverAck{}, fmt.Errorf("session_rollover: read the conversation: %w", err)
	}
	pending := &PendingRollover{
		ID:                newRolloverID(),
		RequestedAt:       now,
		ContextPercent:    EstimateUsage(target, 0).Percent,
		Epoch:             target.Epoch,
		NativeIdentity:    target.NativeIdentity,
		MachineID:         target.MachineID,
		PreviousSessionID: target.SessionID,
		Reason:            textfmt.ClipBytes(textfmt.OneLine(textfmt.StripTerminalEscapes(req.Reason)), 200),
		Brief:             req.HandoffBrief,
		Watermark:         watermarkOf(tail, now),
	}

	d.mu.Lock()
	if d.pending != nil && (d.pending.CuttingOver || d.pending.Auto) {
		d.mu.Unlock()
		return RolloverAck{}, errors.New("session_rollover: cutover is already in progress")
	}
	d.pending = pending
	d.mu.Unlock()

	return RolloverAck{RolloverID: pending.ID, PreviousSessionID: target.SessionID}, nil
}

// OnTurnEnded executes an armed deferred cutover once the current turn finishes and persists.
// Automatic rollover asks for a brief before opening a new native segment.
func (d *Domain) OnTurnEnded(ctx context.Context, machine, sessionID string) CutoverOutcome {
	if d == nil || d.host == nil || sessionID == "" {
		return CutoverOutcome{}
	}

	d.mu.Lock()
	if d.pending != nil && !d.pending.Auto && d.pending.PreviousSessionID == sessionID && (machine == "" || d.pending.MachineID == "" || d.pending.MachineID == machine) {
		if d.pending.CuttingOver {
			d.mu.Unlock()
			return CutoverOutcome{}
		}
		d.pending.CuttingOver = true
		snap := *d.pending
		d.mu.Unlock()
		return d.cutOver(ctx, snap)
	}
	d.mu.Unlock()

	return d.automatic(ctx, machine, sessionID, true)
}

// A busy switch is eligible at the next idle edge. RetryAt also releases the
// handover hold through a Manager replacement.
func (d *Domain) deferSwitch(ctx context.Context, p PendingRollover) {
	if p.RetryAt.IsZero() {
		p.RetryAt = p.RequestedAt
		if p.Auto {
			if err := d.save(context.WithoutCancel(ctx), p); err != nil {
				d.logf("assistant: rollover: defer %s: %v", p.ID, err)
			}
		}
	}
	d.mu.Lock()
	if d.pending != nil && d.pending.ID == p.ID {
		d.pending.CuttingOver = false
		d.pending.RetryAt = p.RetryAt
	}
	d.mu.Unlock()
}

// cutOver switches to the next segment. Its checkpoint is read now that the turn is over, so decisions and task changes
// made during the closing turn are in it.
func (d *Domain) cutOver(ctx context.Context, p PendingRollover) CutoverOutcome {
	// CuttingOver holds what waits for the conversation: a switch that hangs must end.
	switching, cancel := context.WithTimeout(ctx, briefTimeout)
	defer cancel()
	checkpoint, err := d.host.Checkpoint(switching, CheckpointRequest{ID: p.ID, MachineID: p.MachineID, SessionID: p.PreviousSessionID,
		Reason: p.Reason, ContextPercent: p.ContextPercent, Brief: p.Brief})
	var res CutoverResult
	if err == nil {
		res, err = d.host.CreateAndSwitchMain(switching, CutoverRequest{Checkpoint: checkpoint, Epoch: p.Epoch, NativeIdentity: p.NativeIdentity, RolloverID: p.ID,
			MachineID: p.MachineID, PreviousSessionID: p.PreviousSessionID, Auto: p.Auto})
	}
	if err != nil {
		// An owner input or question may have won admission while collecting state.
		// Reuse the brief on the next idle edge, without sending another prompt.
		if busy(err) {
			d.deferSwitch(ctx, p)
			return CutoverOutcome{}
		}
		// One more attempt at a later quiet boundary can recover a transient
		// failure before admission. Never spend another turn on the same brief.
		retry := p.Auto && !p.RetryAt.After(p.RequestedAt)
		if retry {
			p.RetryAt = d.now().Add(cooldown)
			if saveErr := d.save(context.WithoutCancel(ctx), p); saveErr != nil {
				d.logf("assistant: rollover: record failure of %s: %v", p.ID, saveErr)
			}
		} else {
			d.finish(ctx, p)
		}
		d.mu.Lock()
		if d.pending != nil && d.pending.ID == p.ID {
			if retry {
				d.pending.CuttingOver, d.pending.RetryAt = false, p.RetryAt
			} else {
				d.clearPendingLocked()
			}
		}
		d.lastCutoverError = err.Error()
		d.mu.Unlock()
		d.logf("assistant: rollover: cutover %s from %s failed (fail-open, keeping session): %v", p.ID, p.PreviousSessionID, err)
		return CutoverOutcome{
			Executed:     true,
			Auto:         p.Auto,
			Failed:       true,
			OldSessionID: p.PreviousSessionID,
			Err:          err,
		}
	}

	d.finish(ctx, p)
	now := d.now()
	event := RolloverEvent{
		Type: assistantwire.SessionRolloverEvent, Conversation: cmp.Or(res.NewSessionID, p.PreviousSessionID), RolloverID: p.ID, MachineID: cmp.Or(res.MachineID, p.MachineID),
		FromSessionID: p.PreviousSessionID, ToSessionID: cmp.Or(res.NewSessionID, p.PreviousSessionID),
		TranscriptRef: checkpoint.TranscriptRef, Reason: p.Reason, Auto: p.Auto, At: now.Format(time.RFC3339Nano),
		SegmentPending: res.SegmentPending, Handoff: checkpoint.Snapshot,
	}
	if res.SegmentPending {
		// The switch owns durable input ordering, handoff delivery and acceptance.
		// Never replay the old transcript or consume the seed on the public ID.
		d.mu.Lock()
		d.clearPendingLocked()
		d.lastCutoverError = ""
		if !p.Auto {
			d.lastRolloverAt = now
		}
		d.mu.Unlock()
		d.host.EmitEvent(ctx, event)
		return CutoverOutcome{Executed: true, Auto: p.Auto, OldSessionID: p.PreviousSessionID, SegmentPending: true}
	}

	d.mu.Lock()
	if d.pending != nil && d.pending.ID == p.ID {
		d.clearPendingLocked()
	}
	d.lastRolloverAt = now
	d.lastCutoverError = ""
	d.lastCutoverFrom = p.PreviousSessionID
	d.lastCutoverTo = res.NewSessionID
	if d.cutoverTargets == nil {
		d.cutoverTargets = make(map[string]string)
	}
	d.cutoverTargets[p.PreviousSessionID] = res.NewSessionID
	d.rolloverCount++
	d.observedTurns = 0
	d.mu.Unlock()

	// Collect any late transcript messages that arrived after Watermark during the closing turn.
	var tailMsgs []PendingMessage
	if tailItems, tailErr := d.host.ReadTailItems(ctx, p.MachineID, p.PreviousSessionID); tailErr == nil {
		tailMsgs = ExtractWindowMessages(tailItems, p.Watermark)
	} else {
		d.logf("assistant: rollover: read tail items for watermark replay (%s): %v", p.PreviousSessionID, tailErr)
	}

	replayed := 0
	for _, msg := range tailMsgs {
		if delErr := d.host.DeliverMessage(ctx, res.MachineID, res.NewSessionID, msg); delErr != nil {
			d.logf("assistant: rollover: replay message %s to %s failed: %v", msg.ID, res.NewSessionID, delErr)
			continue
		}
		replayed++
	}

	event.ReplayedMessages = replayed + res.RehomedRelays + res.RehomedUndelivered
	d.host.EmitEvent(ctx, event)

	return CutoverOutcome{
		Executed:      true,
		Auto:          p.Auto,
		OldSessionID:  p.PreviousSessionID,
		NewSessionID:  res.NewSessionID,
		ReplayedCount: replayed,
		RehomedCount:  res.RehomedRelays + res.RehomedUndelivered,
	}
}

// CutoverTarget returns the latest successor session ID if oldSessionID was rolled over,
// walking transitive chains so callers that cached an older main ID route to the current one.
func (d *Domain) CutoverTarget(oldSessionID string) (string, bool) {
	if d == nil || oldSessionID == "" {
		return "", false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	cur := oldSessionID
	seen := 0
	for next, ok := d.cutoverTargets[cur]; ok && next != "" && next != cur && seen < 16; next, ok = d.cutoverTargets[cur] {
		cur = next
		seen++
	}
	if cur == oldSessionID {
		return "", false
	}
	return cur, true
}

func sameTarget(target SessionTarget, machine, sessionID string) bool {
	if target.SessionID == "" || sessionID == "" || target.SessionID != sessionID {
		return false
	}
	if machine != "" && target.MachineID != "" && target.MachineID != machine {
		return false
	}
	return true
}

func newRolloverID() string {
	return "rov_" + randomHex(8)
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
