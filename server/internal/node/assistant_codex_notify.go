package node

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver"
	"github.com/shannon0321/jarvis/server/internal/node/segmentjournal"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// codexLineMax is the longest app-server line read; a var so tests can lower it.
var codexLineMax = 64 * 1024 * 1024

func (c *codexConn) notification(method string, params json.RawMessage) {
	n, p := c.p.ownerOr(c.n), c.p
	ev, ok := appserver.DecodeEvent(method, params)
	if !ok {
		return
	}
	c.mu.Lock()
	thread := c.threadID
	c.mu.Unlock()
	if ev.ThreadID != "" && thread != "" && ev.ThreadID != thread {
		return // a subagent's thread: its items are in the main rollout's events anyway
	}
	if n.lifecycle != nil && (ev.Kind == appserver.TurnStarted || ev.Kind == appserver.TurnCompleted) {
		if err := n.lifecycle.CodexTurn(p.id, ev.Turn.ID, method, ev.Turn.Status); err != nil {
			n.logger.Printf("lifecycle Codex turn: %v", err)
		}
	}
	switch ev.Kind {
	case appserver.ThreadSettings:
		c.mu.Lock()
		c.speedModel = firstNonEmpty(ev.Settings.Model, c.speedModel)
		if ev.Settings.Effort != "" {
			c.appliedEffort = ev.Settings.Effort
		}
		if tier := codex.ServiceTier(ev.Settings.ServiceTier); tier != "" {
			c.serviceTier = tier
			c.serviceTierRevision++
		}
		c.mu.Unlock()
		n.notifyCodex()
	case appserver.TurnStarted:
		n.ttft.armIfUnarmed(p.id, time.Now(), ev.Turn.ID)
		c.mu.Lock()
		c.contextEvents.BindIdleCompactionTurn(ev.Turn.ID, c.lastTurnID)
		c.turnID = ev.Turn.ID
		c.loop = codexCompactionLoop{}
		c.unretriedError, c.unretriedKind, c.unretriedStatus = "", "", 0
		c.resetReasoningLocked()
		c.mu.Unlock()
		p.mu.Lock()
		had := p.partial.Len() > 0
		p.partial.Reset()
		p.partialPhase, p.deltaSent, p.deltaPhase = "", "", ""
		p.turnError = ""
		p.turnErrorKind = ""
		resumed := !p.busy
		p.busy = true
		p.lastActive = time.Now()
		p.mu.Unlock()
		if resumed {
			n.notifySessions()
		}
		if had {
			n.emitDelta(p.id, "")
		}
	case appserver.ItemStarted:
		if ev.Item.Type == "contextCompaction" {
			c.mu.Lock()
			if c.turnID == "" {
				c.contextEvents.BindIdleCompactionTurn(ev.TurnID, c.lastTurnID)
			}
			c.mu.Unlock()
			return
		}
		if ev.Item.Type == "fileChange" {
			c.mu.Lock()
			c.files[ev.Item.ID] = ev.Item.Paths()
			c.mu.Unlock()
		}
		if ev.Item.Type == "mcpToolCall" {
			var call struct {
				Server string `json:"server"`
				Tool   string `json:"tool"`
			}
			_ = json.Unmarshal(ev.Item.Raw, &call)
			c.mu.Lock()
			if c.mcpCalls == nil {
				c.mcpCalls = map[string]codexMCPCall{}
			}
			c.mcpCalls[ev.Item.ID] = codexMCPCall{call.Server, call.Tool}
			c.mu.Unlock()
		}
		if ev.Item.Type != "agentMessage" && ev.Item.Type != "reasoning" {
			return
		}
		c.mu.Lock()
		c.resetReasoningLocked()
		if ev.Item.Type == "reasoning" {
			c.reasoningItem = ev.Item.ID
		}
		c.mu.Unlock()
		// A new message or reasoning block: clear the previous live copy so it is not shown twice.
		p.mu.Lock()
		had := p.partial.Len() > 0
		prevPhase := p.partialPhase
		p.partial.Reset()
		p.partialPhase, p.deltaSent, p.deltaPhase = "", "", ""
		p.lastActive = time.Now()
		p.mu.Unlock()
		if had {
			n.emitDeltaPhase(p.id, "", prevPhase)
		}
	case appserver.AgentMessageDelta:
		if ev.Delta != "" {
			n.ttft.firstToken(p.id, time.Now(), ev.TurnID)
		}
		p.mu.Lock()
		if p.partialPhase != "" {
			p.partial.Reset()
			p.partialPhase, p.deltaSent, p.deltaPhase = "", "", ""
			p.lastDelta = time.Time{}
		}
		p.partial.WriteString(ev.Delta)
		text := n.partialGrewLocked(p)
		p.lastActive = time.Now()
		p.mu.Unlock()
		if text != "" {
			n.emitDelta(p.id, text)
		}
	case appserver.ReasoningDelta:
		if ev.Delta == "" {
			return
		}
		n.ttft.firstToken(p.id, time.Now(), ev.TurnID)
		c.mu.Lock()
		if ev.ItemID != "" && ev.ItemID != c.reasoningItem {
			c.resetReasoningLocked()
			c.reasoningItem = ev.ItemID
		}
		if ev.ReasoningSummary {
			if c.reasoningSummary == nil {
				c.reasoningSummary = map[int]string{}
			}
			c.reasoningSummary[ev.SummaryIndex] += ev.Delta
		} else {
			if c.reasoningContent == nil {
				c.reasoningContent = map[int]string{}
			}
			c.reasoningContent[ev.ContentIndex] += ev.Delta
		}
		full := joinCodexReasoning(c.reasoningSummary, c.reasoningContent)
		c.mu.Unlock()
		if full == "" {
			return
		}
		p.mu.Lock()
		if p.partialPhase != proto.TurnPhaseThinking {
			p.partialPhase, p.deltaSent, p.deltaPhase = proto.TurnPhaseThinking, "", ""
			p.lastDelta = time.Time{}
		}
		p.partial.Reset()
		p.partial.WriteString(full)
		text := n.partialGrewLocked(p)
		p.lastActive = time.Now()
		p.mu.Unlock()
		if text != "" {
			n.emitDeltaPhase(p.id, text, proto.TurnPhaseThinking)
		}
	case appserver.TokenUsageUpdated:
		model := c.turnModel()
		if input := ev.TokenUsage.Last.Input; input != nil && *input >= 0 {
			c.mu.Lock()
			valid := c.contextEvents.Accept(c.turnID, "", ev.TurnID, ev.TokenUsage.Total.Tokens)
			config := c.contextConfig
			c.mu.Unlock()
			if valid {
				reading := ev.TokenUsage.Reading()
				n.prefixObserver().Request(p.id, model, fmt.Sprint(ev.TokenUsage.Total.Tokens), reading)
				c.noteRequest(*input, ev.TokenUsage.Window, model)
				p.mu.Lock()
				row := proto.Session{Facets: p.liveContext, Model: model}
				at := harness.ContextPositionOf(row)
				updated := p.observeContextLocked(at, codex.ContextSample(row, reading, config))
				p.mu.Unlock()
				if updated {
					n.notifySessionsSoon()
				}
			}
		}
	case appserver.ThreadCompacted:
		c.compacted(ev.TurnID, "")
	case appserver.ItemCompleted:
		c.mu.Lock()
		delete(c.files, ev.Item.ID)
		delete(c.mcpCalls, ev.Item.ID)
		op := c.segmentInput
		applied := ev.Item.Type == "userMessage" && ev.Item.ClientID != "" && ev.Item.ClientID == op.Client && ev.ThreadID == op.Session
		if applied {
			c.segmentApplied = true
		}
		c.mu.Unlock()
		if applied {
			if err := c.persistApplication(n.dir, op); err != nil {
				n.logger.Printf("segment input receipt: %v", err)
			}
			if r, ok := n.echoes.nativeLine(op.Session, op.Client, ev.Item.ID); ok {
				n.notifyEcho(r)
			}
		}
		if ev.Item.Type == "contextCompaction" {
			c.compacted(ev.TurnID, ev.Item.ID)
		}
		if ev.Item.Type == "reasoning" {
			c.mu.Lock()
			c.resetReasoningLocked()
			c.mu.Unlock()
		}
		if ev.Item.Type == "agentMessage" {
			if ix, ok := ev.AsyncQuestion(p.id, p.cwd, time.Now(), nodeclient.HookTimeout); ok && thread != "" && ev.ThreadID == thread {
				ix.SessionTitle = n.assistantTitle(p.id, p.cwd)
				go c.askAsyncQuestion(ix)
			}
			n.emitDelta(p.id, ev.CompletedMessage(time.Now())) // until history contains the item
		}
		if f, err := n.file(p.id); err == nil {
			n.refresh(p.id, f)
		}
		if ev.Item.Type == "reasoning" {
			p.mu.Lock()
			clearThinking := p.partialPhase == proto.TurnPhaseThinking
			if clearThinking {
				p.partial.Reset()
				p.partialPhase, p.deltaSent, p.deltaPhase = "", "", ""
			}
			p.mu.Unlock()
			if clearThinking {
				n.emitDeltaPhase(p.id, "", proto.TurnPhaseThinking)
			}
		}
	case appserver.TurnCompleted:
		c.mu.Lock()
		activeTurn := c.turnID
		if ev.Turn.ID != "" && ev.Turn.ID == c.lastTurnID || activeTurn != "" && activeTurn != ev.Turn.ID ||
			!c.contextEvents.CompleteTurn(activeTurn, ev.Turn.ID) {
			c.mu.Unlock()
			return
		}
		c.turnID, c.lastTurnID = "", ev.Turn.ID
		unretriedErr, unretriedKind, unretriedStatus := c.unretriedError, c.unretriedKind, c.unretriedStatus
		c.unretriedError, c.unretriedKind, c.unretriedStatus = "", "", 0
		c.resetReasoningLocked()
		c.mu.Unlock()
		n.ttft.clearPending(p.id)
		if activeTurn == "" {
			p.mu.Lock()
			p.ownerTurn = false
			p.mu.Unlock()
		}
		failure, failureKind, status := ev.Failure, ev.FailureKind, ev.FailureHTTPStatus
		if unretriedErr != "" && ev.Turn.Status != "interrupted" && ev.Turn.Status != "completed" &&
			(failure == "" || failure == transcript.CodexTurnFailed && len(bytesTrimSpace(ev.Turn.Error)) == 0) {
			failure, failureKind, status = unretriedErr, unretriedKind, unretriedStatus
		}
		if stop := c.endTurnLoop(); stop != "" {
			// The loop's interrupt (assistant_codex_compaction_loop.go): the user's to act on, never a "Continue".
			if failure == "" {
				failure, failureKind, status = stop, proto.TurnErrorUser, 0
			}
		}
		if failure != "" {
			n.logger.Printf("assistant codex %s: turn %s: %s", short(p.id), ev.Turn.Status, failure)
		}
		recovering := n.recoverAssistantResultFor(p, nil, failure != "", failure, status, failureKind)
		if !recovering {
			n.clearAssistantRecovery(p, failure == "")
		}
		p.mu.Lock()
		if !recovering {
			p.busy, p.ownerTurn = false, false
		}
		p.turnError = failure
		p.turnErrorKind = failureKind
		p.lastActive = time.Now()
		p.partial.Reset()
		p.partialPhase, p.deltaSent, p.deltaPhase = "", "", ""
		manual := p.manual
		p.manual, p.compacting = false, false
		p.mu.Unlock()
		if manual { // the turn the compaction ran in ended before its item came: done, unless it failed
			n.compactionEnded(p.id, snippet(failure))
		}
		if f, err := n.file(p.id); err == nil {
			n.refresh(p.id, f)
		}
		n.emitDelta(p.id, "")
		if !recovering {
			n.notifySessions()
		}
		go c.syncTasks(context.Background())
	case appserver.ThreadReverted:
		c.mu.Lock()
		c.unretriedError, c.unretriedKind, c.unretriedStatus = "", "", 0
		c.resetReasoningLocked()
		c.mu.Unlock()
		p.mu.Lock()
		p.partial.Reset()
		p.partialPhase, p.deltaSent, p.deltaPhase = "", "", ""
		p.turnError, p.turnErrorKind = "", ""
		p.mu.Unlock()
		if f, err := n.file(p.id); err == nil {
			n.refresh(p.id, f)
		}
		n.emitDelta(p.id, "")
		n.notifyCodex()
	case appserver.UnretriedError:
		failure, failureKind, status := ev.Failure, ev.FailureKind, ev.FailureHTTPStatus
		if failure == "" {
			failure = firstNonEmpty(ev.Error.Message, ev.Error.AdditionalDetails, transcript.CodexTurnFailed)
		}
		n.logger.Printf("assistant codex %s: %s", short(p.id), failure)
		c.mu.Lock()
		c.unretriedError, c.unretriedKind, c.unretriedStatus = failure, failureKind, status
		idle := c.turnID == ""
		c.mu.Unlock()
		p.mu.Lock()
		p.turnError = failure
		p.turnErrorKind = failureKind
		p.lastActive = time.Now()
		p.mu.Unlock()
		if f, err := n.file(p.id); err == nil {
			n.refresh(p.id, f)
		}
		if idle {
			n.notifySessions()
		}
	case appserver.RequestResolved:
		// Answered some other way (the turn was interrupted): drop the phone's question.
		c.mu.Lock()
		cancel := c.asks[string(ev.RequestID)]
		c.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	}
}

// The event can be earlier than the send response. Retain a failed write for
// reconciliation by the same grant without holding the connection lock over I/O.
func (c *codexConn) persistApplication(dir string, op segmentjournal.Operation) error {
	c.mu.Lock()
	pending := c.segmentApplied && c.segmentInput == op
	c.mu.Unlock()
	if !pending {
		return nil
	}
	if err := op.Native(dir, false); err != nil {
		return err
	}
	c.mu.Lock()
	if c.segmentInput == op {
		c.segmentApplied = false
		c.segmentInput = segmentjournal.Operation{}
	}
	c.mu.Unlock()
	return nil
}

func (c *codexConn) askAsyncQuestion(ix proto.Interaction) {
	ctx := context.WithValue(context.Background(), codexApprovalOwner{}, c)
	n := c.p.ownerOr(c.n)
	if answer, ok, _ := n.ask(ctx, ix); ok && !answer.Cancel {
		if text := transcript.CodexQuestionReply(ix.ToolUseID, ix.Questions, answer.Answers); text != "" {
			if _, err := n.assistantSend(ctx, ix.SessionID, c.p.cwd, c.p.launcher, text, nil, "", ""); err != nil {
				n.logf("Codex question %s: %v", ix.ID, err)
			}
		}
	}
}

func (c *codexConn) read(r io.Reader) {
	err := appserver.ReadMessages(r, codexLineMax, c.receive)
	stopUnreadAssistant(c.p.ownerOr(c.n).logger, c.p, "codex "+c.key, err)
}

func (c *codexConn) receive(m codexMessage) { c.rpcWire().Receive(m) }

func (c *codexConn) resetReasoningLocked() {
	c.reasoningItem = ""
	clear(c.reasoningSummary)
	clear(c.reasoningContent)
}

func joinCodexReasoning(summary, content map[int]string) string {
	if text := joinCodexReasoningParts(summary); text != "" {
		return text
	}
	return joinCodexReasoningParts(content)
}

func joinCodexReasoningParts(parts map[int]string) string {
	if len(parts) == 0 {
		return ""
	}
	sections := make([]string, 0, len(parts))
	for _, index := range slices.Sorted(maps.Keys(parts)) {
		if section := strings.TrimSpace(parts[index]); section != "" {
			sections = append(sections, section)
		}
	}
	return strings.Join(sections, "\n\n")
}

func bytesTrimSpace(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "null" {
		return ""
	}
	return s
}
