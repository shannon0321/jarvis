package node

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantskills"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/harnesswire"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/runtime"
	"github.com/shannon0321/jarvis/server/internal/node/hookengine"
	"github.com/shannon0321/jarvis/server/internal/node/runnergen"
	"github.com/shannon0321/jarvis/server/internal/node/sessiontools"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

var claimMethods = map[string]bool{"session.send": true, "session.items": true, "session.item": true, "session.image": true,
	"session.visualization": true, "session.fork": true,
	"session.watch": true, "session.info": true, "session.interrupt": true}

// awayReads are the calls the node answers itself for a session of a runtime that is away whose conversation is a
// Claude transcript here (runtimeaway.go): its content, its info and the watch of its transcript.
var awayReads = map[string]bool{"session.items": true, "session.item": true, "session.image": true, "session.visualization": true,
	"session.watch": true,
	"session.info":  true}

// runtimeClaimTimeout bounds asking one runtime whether it has a session.
var runtimeClaimTimeout = 5 * time.Second

// runtimeFor is the runtime a hub call about session id goes to: the one listing it, else the one that listed it
// before (an older session it no longer lists), else — for a session this machine has nothing else for (no agent, no
// transcript) — the first connected runtime that answers for it. A session of a runtime that is not connected now is
// refused (errRuntimeAway): it is not a Claude session to resume in a terminal. Only its content is read meanwhile
// when its conversation is a Claude transcript here (runtimeaway.go).
//
// A session none of them has, whose id is one a runtime gives its own sessions ("<runtime id>-…": Paseo's
// paseo-<agent id>), is refused with that runtime's not-found when it says it does not have it (an agent of another
// provider archived or deleted in Paseo, opened from an old link): the node has nothing of it either, and answered with
// its own transcript lookup's failure, a 502 the apps showed as the computer failing (#8131).
//
// Antigravity's runtime adds proto.NotFoundUnknownSession once it has ruled out a start of the session. The node passes
// that on as readReason gives its own: for a read, with its records loaded, none of the session, and no start of it here
// that the runtime may not have yet. It holds for this answer alone, as a start can come before the next one.
func (n *Node) runtimeFor(ctx context.Context, method, id string) (*runtimeConn, error) {
	if id == "" || !strings.HasPrefix(method, "session.") || method == "session.start" {
		return nil, nil
	}
	if rh := n.runtimeHost; rh != nil { // moving between runner generations: the call goes where it lands (runnergen)
		c := rh.coordinator()
		if (method == "session.send" || method == proto.MethodSessionSendUnseen) && c.Moves.Parked(id) {
			var runners []runnergen.Runner
			for _, h := range rh.reg.runners() {
				runners = append(runners, genRunner{h, rh.reg})
			}
			if err := c.Resume(ctx, id, runners); err != nil {
				return nil, err
			}
		}
		if err := c.Moves.Wait(ctx, id, runtimeClaimTimeout); err != nil {
			return nil, err
		}
	}
	h, label, known := n.runtimes.belongs(id)
	if h != nil && (method == "session.send" || method == proto.MethodSessionSendUnseen) && h.isDraining() &&
		n.runtimeHost != nil && n.runtimeHost.moveNow(ctx, h, id) {
		h, label, known = n.runtimes.belongs(id) // its next turn runs on the current generation
	}
	if n.runtimeHost != nil && n.runtimeHost.coordinator().Moves.Moving(id) {
		return nil, runnergen.ErrMoving
	}
	if h != nil {
		return h, nil
	}
	if known {
		if awayReads[method] && n.runtimeTranscript(id) != "" {
			return nil, nil // the node reads the transcript (n.file), as it does while the runtime lists the session
		}
		if claimMethods[method] || method == "session.rename" || method == "session.close" || method == "session.rewind" || method == "session.archive" || method == "session.unarchive" ||
			method == "session.queue.edit" || method == "session.queue.send_now" {
			return nil, errRuntimeAway(label)
		}
		return nil, nil // unwatching and the like: nothing to refuse
	}
	if !claimMethods[method] || !runtimeIDRe.MatchString(id) {
		return nil, nil
	}
	conns := n.runtimes.askable(id)
	if len(conns) == 0 {
		// Asked lately: what the runtime whose id it is said then, unless this machine has the session by now.
		if gone := n.runtimes.goneOf(id); gone != nil && !n.hasOwnSession(id) {
			return nil, gone
		}
		return nil, nil
	}
	if !strings.HasPrefix(id, "agy-") && n.hasOwnSession(id) {
		return nil, nil
	}
	// Looked up before the runtime is asked: it knows of every start that is over by now.
	starting := n.startingSession(id) || n.runtimeHost != nil && n.runtimeHost.mutations.Starting(id)
	var gone error
	for _, c := range conns {
		cctx, cancel := context.WithTimeout(ctx, runtimeClaimTimeout)
		var page runtimeAgyFields
		err := c.peer.Call(cctx, "session.items", map[string]any{"session_id": id, "limit": 1}, &page)
		cancel()
		if hasSession(err) {
			c.setAgyRefs(map[string]runtimeAgyFields{id: page}, n.home, true)
			n.runtimes.claim(c, id)
			return c, nil
		}
		if rpcCode(err) == codeNotFound && strings.HasPrefix(id, c.id()+"-") {
			gone = err
		}
	}
	n.runtimes.unclaim(id, withoutUnknownSession(gone))
	if starting || !transcriptCalls[method] || !n.recordsLoaded() || n.knownSession(id) {
		gone = withoutUnknownSession(gone)
	}
	return nil, gone
}

// withoutUnknownSession is a runtime's not-found without the reason proto.NotFoundUnknownSession.
func withoutUnknownSession(gone error) error {
	var refusal *rpc.Error
	var data struct {
		Reason string `json:"reason"`
	}
	if !errors.As(gone, &refusal) || json.Unmarshal(refusal.Data, &data) != nil || data.Reason != proto.NotFoundUnknownSession {
		return gone
	}
	return &rpc.Error{Code: refusal.Code, Message: refusal.Message}
}

// hasSession: a runtime's answer to session.items {limit: 1} says the session is its own. A page does, and so does a
// refusal to read it without starting its agent (proto.CodeNotLoaded: an agent Paseo let go, #8132), which only the
// runtime that has the session gives; the call itself then goes to it, and a watch or a send there starts the agent.
func hasSession(err error) bool {
	return err == nil || rpcCode(err) == proto.CodeNotLoaded
}

// codeNotFound is what a node, or a runtime it asks, answers for a session it does not have (the manager's
// codeSessionNotFound: a card of such a session is withdrawn).
const codeNotFound = "not_found"

// hasOwnSession: this machine has the session itself (a live agent in a terminal, a Claude / Codex and compatible variants record).
func (n *Node) hasOwnSession(id string) bool {
	if _, ok := n.agent(id); ok {
		return true
	}
	if n.transcriptPath(id) != "" {
		return true
	}
	p := n.codexPath(id)
	if p == "" {
		return false
	}
	_, err := os.Stat(p)
	return err == nil
}

// errRuntimeAway: a session of a runtime that is not connected (its app is closed, the plugin is off). Nothing was
// sent; the hub may let the app send it again.
func errRuntimeAway(label string) error {
	return &rpc.Error{Message: fmt.Sprintf("%s 没有连上这台电脑的 Persona（%s 没在运行，或插件没装好），没有发出去", label, label),
		Code: "runtime_away", Data: json.RawMessage(`{"delivered":"none"}`)}
}

// errDriverAway is errRuntimeAway for a question about a launcher that runs the CLI kind: there was nothing to send.
func errDriverAway(ctx context.Context, kind string) error {
	name := cmp.Or(modelcatalog.Builtin(kind).DisplayName, kind)
	return &rpc.Error{Code: "runtime_away", Message: i18n.T(i18n.From(ctx), "rpc-errors.driver_away", i18n.Args{"agent": name})}
}

// errRuntimeUnsupported: a session.* call the session's runtime has nothing for (no terminal, no TUI modes, a cap it
// did not declare). Like a terminal host lacking a capability (host.ErrUnsupported), the text starts with
// "unsupported": the hub reads that prefix (a terminal stream it cannot open falls back to reading the screen).
func errRuntimeUnsupported(label, what string) error {
	return &rpc.Error{Message: fmt.Sprintf("unsupported: %s 的会话不支持%s", label, what), Code: "unsupported"}
}

// runtimeCallParams are the parameters of a hub call about a runtime's session that the node looks at.
type runtimeCallParams struct {
	CancelQueued          bool                 `json:"cancel_queued"`
	MessageSource         *proto.MessageSource `json:"message_source"`
	Force                 bool                 `json:"force"`
	OnlyIdle              bool                 `json:"only_idle"`
	SessionID             string               `json:"session_id"`
	Text                  string               `json:"text"`
	Images                []proto.Image        `json:"images"`
	SinceSeq              int                  `json:"since_seq"`
	History               string               `json:"history"`
	FoldWork              bool                 `json:"fold_work"`
	FoldRange             bool                 `json:"fold_range"`
	FromSeq               int                  `json:"from_seq"`
	FromID                string               `json:"from_id"`
	BeforeSeq             int                  `json:"before_seq"`
	LazyImages            bool                 `json:"lazy_images"`
	UserInputs            bool                 `json:"user_inputs"`
	AfterSeq              *int                 `json:"after_seq"`
	ThroughSeq            int                  `json:"through_seq"`
	ThroughID             string               `json:"through_id"`
	Title                 *string              `json:"title"`
	ItemID                string               `json:"item_id"`
	PermissionMode        string               `json:"permission_mode"`
	Effort                string               `json:"effort"`
	Model                 *string              `json:"model"`
	AgentSendSettings     bool                 `json:"agent_send_settings"`
	ToolRole              string               `json:"tool_role"`
	SupervisorEpoch       *int                 `json:"supervisor_epoch"`
	InteractiveTerminalID string               `json:"interactive_terminal_id"`
}

func (r runtimeHello) checkSend(steer bool) error {
	if !r.Caps.Send || steer && !r.Caps.Steer {
		return errRuntimeUnsupported(r.label(), "从手机发消息")
	}
	return nil
}

// checkDestination refuses an unsupported send before closing the source session.
func (p runtimeCallParams) checkDestination(target *runtimeConn) error {
	r := target.declaration()
	if err := r.checkSend(false); err != nil {
		return err
	}
	if p.AgentSendSettings && !*r.Caps.SendModelSettings {
		return r.checkModes(p.SessionID, p.Model)
	}
	return nil
}

// runtimeHandle serves a hub call for a session a runtime lists; handled is false for methods that are not about one
// session (the node answers those itself).
func (n *Node) runtimeHandle(ctx context.Context, h *runtimeConn, method string, params json.RawMessage) (res any, err error, handled bool) {
	hello := h.declaration()
	label, caps := hello.label(), hello.Caps
	call := func(m string, p any) (json.RawMessage, error) { return runtimePeerCall(ctx, h, m, p) }
	var p runtimeCallParams
	_ = json.Unmarshal(params, &p)
	if _, active := n.interactivePanes.Load(p.SessionID); active || p.InteractiveTerminalID != "" && method == "session.keys" {
		switch method {
		case "terminal.watch", "terminal.unwatch", "session.keys", "session.screen", "session.screen.before":
			return nil, nil, false
		}
	}
	agyRef := h.agyOf(p.SessionID)
	if agyRef.Conversation != "" {
		if out, err, handled := n.runtimeAgyCall(ctx, h, method, p, params, call); handled {
			return out, err, true
		}
	}

	// A session whose conversation is a Claude transcript here (runtimetranscript.go): its content is the node's.
	if n.runtimeTranscript(p.SessionID) != "" {
		if transcriptCalls[method] {
			return nil, nil, false // node.handle reads the transcript (n.file)
		}
		if res, err, handled := n.runtimeTranscriptCall(ctx, h, method, p, call); handled {
			return res, err, true
		}
	}
	// A session in a terminal pane (a pi in herdr, pi.go): the pane is the engine's — the screen, the keys, closing
	// it, its tab's name — and the rest is the runtime's.
	if a, inPane := n.agent(p.SessionID); inPane && a.PaneID != "" {
		switch method {
		case "session.keys", "session.screen", "session.screen.before", "terminal.watch", "terminal.unwatch", "session.close":
			return nil, nil, false
		case "session.rename":
			if p.Title == nil || strings.TrimSpace(*p.Title) == "" {
				return nil, nil, false
			}
		}
	}
	switch method {
	case "session.items":
		if p.UserInputs {
			index, err := n.runtimeUserInputs(ctx, p.SessionID, func(params any) (json.RawMessage, error) { return call("session.items", params) })
			return index, err, true
		}
		out, err := call("session.items", params)
		if err != nil {
			return nil, err, true
		}
		ranged := p.ThroughSeq > 0
		foldRange := ranged && p.FoldRange && p.FromSeq >= 0 && p.FromSeq <= p.ThroughSeq
		fold := p.FoldWork && p.AfterSeq == nil && (!ranged || foldRange)
		if !fold && !n.echoes.known(p.SessionID) && !n.ttft.has(p.SessionID) {
			return out, nil, true
		}
		var page conversationlog.RelayPage
		if json.Unmarshal(out, &page) != nil || page.Items == nil {
			return out, nil, true
		}
		items, changed := n.runtimeItems(p.SessionID, page.Values(), p.BeforeSeq == 0 && !ranged)
		if fold && foldRange {
			if page.More == nil || *page.More && len(items) == 0 {
				return out, nil, true
			}
			for _, item := range items {
				if item.Seq < p.FromSeq || item.Seq > p.ThroughSeq {
					return out, nil, true
				}
			}
			through := p.ThroughSeq
			if *page.More {
				through = items[len(items)-1].Seq
			}
			var found bool
			items, found = transcript.FoldWorkRange(items, p.FromSeq, p.ThroughSeq, *page.More, p.FromID, p.ThroughID)
			if !found {
				return map[string]any{"items": []proto.Item{}}, nil, true
			}
			page.FoldedRange, page.FromSeq, page.ToSeq = new(true), &p.FromSeq, &through
		} else if fold {
			items = transcript.FoldWork(items)
		} else if !changed {
			return out, nil, true
		}
		page.SetItems(items)
		return page, nil, true
	case "session.image", "session.item", "session.visualization":
		out, err := call(method, params)
		return out, err, true
	case "session.watch":
		attempt := n.runtimes.watch(h, p.SessionID, p.SinceSeq, p.History, rpc.ConnContext(ctx))
		params := map[string]any{"session_id": p.SessionID, "since_seq": p.SinceSeq}
		if p.History != "" {
			params["history"] = p.History
		}
		_, err := call("session.watch", params)
		if err != nil {
			n.runtimes.watchFailed(h, p.SessionID, attempt, err)
		}
		return okResult(err), err, true
	case "session.unwatch":
		n.runtimes.unwatch(p.SessionID)
		_, err := call("session.unwatch", map[string]any{"session_id": p.SessionID})
		return okResult(err), err, true
	case "session.send", proto.MethodSessionSendUnseen, proto.MethodSessionSteer:
		steer := method == proto.MethodSessionSteer
		if err := hello.checkSend(steer); err != nil {
			return nil, err, true
		}
		if !steer && p.AgentSendSettings {
			// Only session.modes can request a reset. An empty model here means effort only.
			if p.Model != nil && *p.Model == "" {
				p.Model = nil
			}
			if p.Effort != "" && !proto.ValidModelID(p.Effort) {
				return nil, unknownEffort(p.Effort), true
			}
		}
		var opts sendOpts
		_ = json.Unmarshal(params, &opts)
		// A session the owner stopped comes back only for the owner, by their own message or Resume, as a terminal's
		// does (stopped.go): a message from anyone else is refused with nothing sent.
		listedRow, _ := h.row(p.SessionID)
		offline := listedRow.Status == proto.StatusOffline
		if stopped := n.stopCause(p.SessionID) == proto.StopUser; stopped && !(opts.OwnerInput && ownerInputExact(params)) {
			return nil, n.stoppedRefusal(p.SessionID), true
		}
		var retry *echoRecord
		var previous *sendRecord
		if method == proto.MethodSessionSendUnseen {
			check := n.checkEcho(ctx, p.SessionID, opts.ClientMsgID)
			switch check.state {
			case proto.EchoSeen:
				return map[string]any{"ok": true}, nil, true
			case proto.EchoKnownUnseen:
				retry, previous = &check.record, check.previous
			default:
				return nil, echoUnconfirmed(), true
			}
		}
		// A send may start the Agent's program in its folder, which would hang there if this computer holds it back.
		if err := n.folderReadable(ctx, listedRow.Cwd); err != nil {
			return nil, err, true
		}
		outcome, err := n.sends.onceReplacing(cmp.Or(opts.ClientMsgID, opts.OnceID), p.SessionID, previous, func(result *sendResult) error {
			destinationID := p.SessionID
			row, _ := h.row(p.SessionID)
			switchable := runtimeSwitchSession(h, row)
			if switchable || retry != nil || opts.ContextBindingFingerprint != "" {
				unlock, err := n.inputTurn(ctx, p.SessionID)
				if err != nil {
					return err
				}
				defer unlock()
				row, _ = h.row(p.SessionID)
			}
			if opts.ContextBindingFingerprint != "" {
				binding := contextpolicy.Binding(row)
				if binding == nil || binding.Fingerprint != opts.ContextBindingFingerprint {
					return rpc.NotSent(contextpolicy.Refuse(contextpolicy.StaleBinding))
				}
			}
			var after echoAfter
			if opts.ClientMsgID != "" {
				after = echoAfter{seq: n.runtimes.lastPushed(p.SessionID), in: echoInRuntime}
				if agyRef.Conversation != "" {
					after = n.agyEchoBase(p.SessionID)
				} else if n.runtimeTranscript(p.SessionID) != "" {
					after = n.echoBase(p.SessionID)
				}
			}
			if retry != nil {
				check := n.readEcho(ctx, p.SessionID, opts.ClientMsgID)
				if check.state == proto.EchoSeen {
					return nil
				}
				if check.state != proto.EchoKnownUnseen || !check.record.SentAt.Equal(retry.SentAt) {
					return echoUnconfirmed()
				}
				retry, after = &check.record, check.after
			}
			text, err := n.hookInput(ctx, p.SessionID, cmp.Or(row.Agent, h.id()), row.Cwd, p.Text)
			if err != nil {
				return err
			}
			destination := h
			if !steer && switchable && runtimeSwitchSession(h, row) && opts.ApplySwitch && retry == nil {
				destination, destinationID, text, err = n.runtimeSwitch(ctx, h, row, text, p.checkDestination)
				if err != nil {
					return rpc.NotSent(err)
				}
				if destinationID != p.SessionID {
					result.switchedTo = destinationID
					after = echoAfter{seq: n.runtimes.lastPushed(destinationID), in: echoInRuntime}
				}
			}
			return n.sendWithEcho(destinationID, opts.ClientMsgID, text, len(p.Images), after, p.MessageSource, retry, func() error {
				if err := n.syncSupervisorWake(ctx, destination, destinationID, p.SupervisorEpoch); err != nil {
					return rpc.NotSent(err)
				}
				sendText, recoveryID := text, ""
				// An active native turn can still be about to call the hook after its boundary row arrives.
				row, _ := destination.row(destinationID)
				if listedRow.PermissionMode == harnesspolicy.ModeReadOnly || row.PermissionMode == harnesspolicy.ModeReadOnly || ctx.Value(handingOver{}) == harnesspolicy.ModeReadOnly {
					if row.PermissionMode != harnesspolicy.ModeReadOnly {
						return rpc.NotSent(readonlyStartUnsupported())
					}
					if err := destination.checkReadOnly(row.PermissionMode); err != nil {
						return rpc.NotSent(err)
					}
				}
				if !n.isAssistantSession(destinationID) && (!destination.compactionHook() || row.Status != proto.StatusWorking) {
					if st, ok := n.state.Get(destinationID); ok && st.RecoveryPending != "" &&
						st.Guest == nil && st.GuestKind == "" {
						if release, ok := n.recoveryDelivery.TryLock(destinationID); ok {
							defer release()
							if current, _ := n.state.Get(destinationID); current.RecoveryPending == st.RecoveryPending {
								var recovery string
								recovery, recoveryID = n.supervisorRecovery(ctx, destinationID, st.RecoveryPending)
								if recovery != "" {
									sendText = recovery + "\n\n" + sendText
								}
							}
						}
					}
				}
				input := map[string]any{"session_id": destinationID, "text": sendText, "images": p.Images, "client_msg_id": opts.ClientMsgID}
				if !row.Assistant {
					selected, err := n.sessionSelectedSkills(ctx, destinationID, p.Text)
					if err != nil {
						return rpc.NotSent(err)
					}
					if len(selected) > 0 {
						if destination != n.runtimes.ownerOf(destinationID) {
							return rpc.NotSent(skillSelectionError(assistantskills.ErrReference))
						}
						input["selected_skills"] = skillSelection(selected)
					}
				}
				sendCaps := destination.declaration().Caps
				op, granted := segmentOperation(ctx)
				awaitNative := granted && sendCaps.SegmentOutcomes
				if awaitNative {
					input["dispatch_id"] = op.Dispatch
				}
				if sendCaps.PriorityInput && p.MessageSource != nil && p.MessageSource.Kind == proto.SourceSupervision {
					input["supervision_delivery"] = true
				}
				if !steer && p.AgentSendSettings {
					if *sendCaps.SendModelSettings {
						if p.Model != nil {
							input["model"] = *p.Model
						}
						input["effort"] = p.Effort
					} else if _, err := destination.setModes(ctx, destinationID, "", p.Model, p.Effort); err != nil {
						return rpc.NotSent(err)
					}
				}
				sessiontools.SetRuntimeRole(input, p.ToolRole, sendCaps.ToolPreparation)
				sentAt := time.Now()
				n.ttft.arm(destinationID, sentAt, "")
				out, err := runtimePeerCallTimeout(ctx, destination, runtimeSendWait(row), method, input)
				if err = unanswered(err); err != nil {
					if !maybeDelivered(err) {
						n.ttft.disarm(destinationID, sentAt)
					}
					return err
				}
				receipt := harnesswire.ReadSendReceipt(out)
				result.queued, result.sent = receipt.Queued || awaitNative, receipt.Sent && !awaitNative
				if recoveryID != "" {
					n.prefixObserver().Recovery(destinationID, recoveryID, len(sendText)-len(text))
					n.recoverySettled(destinationID, recoveryID)
				}
				if receipt.Queued {
					n.ttft.disarm(destinationID, sentAt)
				}
				return nil
			})
		})
		if !steer && rpcCode(err) == runtimeHandover && ctx.Value(handingOver{}) == nil {
			res, err := n.handOver(ctx, h, p.SessionID, listedRow.PermissionMode, params)
			return res, err, true
		}
		if err == nil && (offline || n.stopCause(p.SessionID) == proto.StopUser) {
			n.observedRunning(p.SessionID)
		}
		reply, err := outcome.runtimeReply(err)
		return reply, err, true
	case "session.interrupt":
		if !caps.Interrupt {
			return nil, errRuntimeUnsupported(label, "中断"), true
		}
		row, _ := h.row(p.SessionID)
		return runtime.Interrupt(call, p.SessionID, p.CancelQueued, caps.InterruptQueue, len(row.Queued) > 0)
	case "session.close":
		if !caps.Close {
			return nil, errRuntimeUnsupported(label, "从手机关闭"), true
		}
		if err := n.switchingRefusal(p.SessionID); err != nil {
			return nil, err, true
		}
		release := n.recovery.lock(p.SessionID) // before the input lock, as a terminal's close takes them
		defer release()
		if p.Force {
			row, listed := h.row(p.SessionID)
			if !listed || n.runtimeAssistant(p.SessionID) || row.Status != proto.StatusBlocked &&
				row.PendingInteractions == 0 && !n.interactionWaits.Pending(p.SessionID) {
				return nil, refusal("agent_busy", "the Agent is no longer waiting for confirmation", nil), true
			}
		}
		if p.OnlyIdle {
			unlock := n.typing.lock(p.SessionID)
			defer unlock()
			switch n.runtimeStatus(h, p.SessionID) {
			case proto.StatusWorking, proto.StatusBlocked:
				return nil, refusal("agent_busy", "the Agent is still running", nil), true
			case proto.StatusOffline:
				return okResult(nil), nil, true
			}
		}
		// A close is the owner's Stop, as a terminal's is (control.go): saved before anything is closed, so neither a
		// delegated resume nor a peer's message brings the session back once its runtime let it go.
		if err := n.saveRuntimeStop(ctx, h, p.SessionID); err != nil {
			return nil, err, true
		}
		closeParams := map[string]any{"session_id": p.SessionID}
		if p.Force {
			closeParams["force"] = true
		}
		if p.OnlyIdle {
			closeParams["only_idle"] = true
		}
		_, err := call("session.close", closeParams)
		if err != nil && n.runtimeStatus(h, p.SessionID) != proto.StatusOffline {
			n.recordRunning(p.SessionID) // it still runs: there was no Stop
		}
		return okResult(err), err, true
	case "session.archive", "session.unarchive":
		// Its own archive (archive.go): one that has none keeps the archive Persona's alone.
		if !caps.Archive || strings.Contains(p.SessionID, subagentSep) {
			return archiveUnsupported(label + " has no archive the node can drive"), nil, true
		}
		if _, err := call(method, map[string]any{"session_id": p.SessionID}); err != nil {
			return nil, err, true
		}
		return nativeArchiveResult{Native: nativeArchiveDone, Via: "runtime"}, nil, true
	case "session.seen":
		// Only a runtime with an unread mark of its own is told (caps.seen); for any other there is nothing to clear.
		if !caps.Seen || strings.Contains(p.SessionID, subagentSep) {
			return okResult(nil), nil, true
		}
		_, err := call("session.seen", map[string]any{"session_id": p.SessionID})
		return okResult(err), err, true
	case "session.rename":
		if p.Title == nil || strings.TrimSpace(*p.Title) == "" {
			return okResult(nil), nil, true // a tab name: these sessions have no tab
		}
		if !caps.Rename {
			return nil, errRuntimeUnsupported(label, "改名"), true
		}
		_, err := call("session.rename", map[string]any{"session_id": p.SessionID, "title": strings.TrimSpace(*p.Title)})
		return okResult(err), err, true
	case "session.screen":
		return map[string]any{"text": "", "status": n.runtimeStatus(h, p.SessionID)}, nil, true
	case "session.info":
		// The counts a transcript gives are unknown here, and usage_unknown says so: the apps leave them out rather than
		// show "0 tokens, 0 turns" (#8261). They stay zero for the apps older than that, which decode them as required
		// numbers and read them as "none yet".
		info := map[string]any{"session_id": p.SessionID, "agent": h.agent(), "context_tokens": 0, "output_tokens": 0,
			"compactions": 0, "turns": 0, "usage_unknown": true}
		var runtimeLauncher, runtimeModel string
		var runtimeWindow int
		for _, s := range h.sessionsCopy() {
			if s.SessionID == p.SessionID {
				info["cwd"], info["model"], info["agent"], info["last_activity"] = s.Cwd, s.Model, s.Agent, s.UpdatedAt
				info["permission_mode"], info["effort"] = s.PermissionMode, s.Effort
				runtimeLauncher, runtimeModel, runtimeWindow = s.Launcher, s.Model, int(s.ContextWindow)
				if h.agent() == agyAgent && (s.ContextTokens > 0 || s.OutputTokens > 0) {
					info["context_tokens"] = int(s.ContextTokens)
					info["output_tokens"] = s.OutputTokens
					delete(info, "usage_unknown")
				}
			}
		}
		if agyRef.Conversation != "" {
			history, err := n.agyReader().Read(agyRef)
			if err != nil {
				return nil, err, true
			}
			if runtimeModel == "" {
				runtimeModel, _ = history.Model()
			}
			history.FillInfoWithPolicy(info, n.agyContextUsagePolicy(p.SessionID, runtimeLauncher, runtimeModel, runtimeWindow))
		}
		// Not in its list (an older session it still has): what the node knows without the list.
		return info, nil, true
	case "session.keys", "session.screen.before", "terminal.watch":
		return nil, errRuntimeUnsupported(label, "终端"), true
	case "terminal.unwatch":
		return okResult(nil), nil, true
	case "session.modes":
		out, err := h.setModes(ctx, p.SessionID, p.PermissionMode, p.Model, p.Effort)
		if row, _ := h.row(p.SessionID); err == nil && row.Capabilities != nil && row.Capabilities.Harness != nil && row.Capabilities.Harness.ModelSwitchPolicy == proto.ModelSwitchPolicyNextTurn {
			return out, nil, true
		}
		return okResult(err), err, true
	case "session.queue.edit":
		if !caps.QueueEdit || strings.Contains(p.SessionID, subagentSep) {
			return nil, errRuntimeUnsupported(label, "这个操作"), true
		}
		var edit struct {
			Keep json.RawMessage `json:"keep"`
		}
		if err := json.Unmarshal(params, &edit); err != nil {
			return nil, err, true
		}
		out, err := call(method, map[string]any{"session_id": p.SessionID, "keep": edit.Keep})
		return out, err, true
	case "session.queue.send_now":
		if !caps.QueueSendNow || strings.Contains(p.SessionID, subagentSep) {
			return nil, errRuntimeUnsupported(label, "这个操作"), true
		}
		if _, err := call(method, map[string]any{"session_id": p.SessionID}); err != nil {
			return nil, err, true
		}
		return map[string]any{"sent": true}, nil, true
	}
	return nil, nil, false
}

func (s sendResult) runtimeReply(err error) (any, error) {
	if err != nil {
		return nil, err
	}
	reply := map[string]any{"ok": true}
	if s.switchedTo != "" {
		reply["session_id"] = s.switchedTo
	}
	if s.queued {
		reply["queued"] = true
	} else if s.sent {
		reply["delivered"] = "sent"
	}
	return reply, nil
}

// A cold send must allow time for startup and cannot interject into a running turn.
func runtimeCold(s proto.Session) bool {
	return s.Starting || s.Status == proto.StatusOffline
}

func runtimeSendWait(s proto.Session) time.Duration {
	if runtimeCold(s) {
		return runtimeStartTimeout
	}
	return runtimeCallTimeout
}

func (r runtimeHello) checkModes(id string, model *string) error {
	if !r.Caps.Modes || model != nil && !r.Caps.Model || strings.Contains(id, subagentSep) {
		return errRuntimeUnsupported(r.label(), "这个操作")
	}
	return nil
}

func (h *runtimeConn) setModes(ctx context.Context, id, mode string, model *string, effort string) (json.RawMessage, error) {
	if err := h.declaration().checkModes(id, model); err != nil {
		return nil, err
	}
	if err := validModes(mode, ""); err != nil {
		return nil, err
	}
	if effort != "" && !proto.ValidModelID(effort) {
		return nil, unknownEffort(effort)
	}
	params := map[string]any{"session_id": id, "permission_mode": mode, "effort": effort}
	if model != nil {
		params["model"] = *model
	}
	return runtimePeerCall(ctx, h, "session.modes", params)
}

func runtimePeerCall(ctx context.Context, h *runtimeConn, method string, params any) (json.RawMessage, error) {
	return runtimePeerCallTimeout(ctx, h, runtimeCallTimeout, method, params)
}

func runtimePeerCallTimeout(ctx context.Context, h *runtimeConn, timeout time.Duration, method string, params any) (json.RawMessage, error) {
	return runtime.Call(ctx, h, timeout, h.label(), method, params)
}

func (n *Node) runtimeStatus(h *runtimeConn, id string) string {
	row, _ := h.row(id)
	return cmp.Or(row.Status, proto.StatusUnknown)
}

// runtimeHandover is the code of a send a runtime hands over instead of taking (it lists the session from disk, and
// has asked the program that runs it to start): handOver delivers it to the runtime that takes the session.
const runtimeHandover = "handover"

var runtimeHandoverWait = 45 * time.Second

type handingOver struct{}

// handOver delivers a send that from (the session's owner) handed over: to the connection that lists the session as
// running once one does (prefer_running), or to the first other runtime that answers for it (an older session it
// does not list; the claim path of runtimeFor), whichever comes first within runtimeHandoverWait. Nothing is sent
// when none does.
func (n *Node) handOver(ctx context.Context, from *runtimeConn, id, mode string, params json.RawMessage) (any, error) {
	ctx = context.WithValue(ctx, handingOver{}, mode)
	forward := func(to *runtimeConn) (any, error) {
		res, err, _ := n.runtimeHandle(ctx, to, "session.send", params)
		return res, err
	}
	deadline := time.Now().Add(runtimeHandoverWait)
	var asked time.Time
	for {
		if r, owner, ok := n.runtimes.rowOf(id); ok && owner != from && r.Status != proto.StatusOffline {
			return forward(owner)
		}
		if time.Since(asked) > 2*time.Second {
			asked = time.Now()
			for _, c := range n.runtimes.ready() {
				if c == from {
					continue
				}
				cctx, cancel := context.WithTimeout(ctx, runtimeClaimTimeout)
				err := c.peer.Call(cctx, "session.items", map[string]any{"session_id": id, "limit": 1}, nil)
				cancel()
				if hasSession(err) {
					n.runtimes.claim(c, id)
					return forward(c)
				}
			}
		}
		if time.Now().After(deadline) {
			return nil, refusal("not_running", fmt.Sprintf("%s 把这个会话交给运行它的程序，%d 秒内没等到它接手，这次没有发送。",
				from.label(), int(runtimeHandoverWait.Seconds())), nil)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

var rpcCode = runtime.ErrorCode

func okResult(err error) any {
	if err != nil {
		return nil
	}
	return map[string]any{"ok": true}
}

var withFlag = runtime.WithFlag
var isRPCError = runtime.IsRPCError

// runtimeToolLifecycle wraps a verified runtime's call before arguments reach the MCP tool and after it returns.
func (n *Node) runtimeToolLifecycle(ctx context.Context, session, name string, args json.RawMessage, call func(json.RawMessage) proto.ToolResult) proto.ToolResult {
	if n.lifecycleHooks == nil {
		return call(args)
	}
	row, _, _ := n.runtimes.rowOf(session)
	tool := hookengine.Tool(name, "", args, nil)
	in := hookwire.Invocation{InvocationID: identity.NewUUID(), Event: hookwire.PreToolCall, Session: n.hookSession(session, row.Agent, row.Cwd)}
	in.Payload, _ = json.Marshal(tool)
	decision, err := n.lifecycleHooks.Gateway(ctx, name, in, func(raw json.RawMessage) bool { return hookwire.ValidToolTransform(tool, raw) })
	if err != nil {
		return proto.TextResult(err.Error(), true)
	}
	if updated := hookengine.UpdatedToolInput(decision); updated != nil {
		tool.ToolInput = updated
	}
	switch decision.Action {
	case hookwire.Deny:
		return proto.TextResult(cmp.Or(decision.Reason, decision.RuleID), true)
	case hookwire.AskOwner, hookwire.AskSupervisor:
		now := time.Now().UTC()
		if err := n.approveHook(ctx, proto.Interaction{ID: in.InvocationID, SessionID: session, SessionTitle: row.Title,
			Cwd: in.Session.Cwd, CreatedAt: now, ExpiresAt: now.Add(nodeclient.HookTimeout), ToolName: name, ToolInput: tool.ToolInput}, decision); err != nil {
			return proto.TextResult(err.Error(), true)
		}
	}
	result := call(tool.ToolInput)
	tool.ToolResult, _ = json.Marshal(result)
	in.Event, in.InvocationID = hookwire.PostToolCall, in.InvocationID+"-result"
	in.Payload, _ = json.Marshal(tool)
	after, _ := n.lifecycleHooks.Gateway(ctx, name, in, nil)
	for _, hint := range append(decision.InjectContext, after.InjectContext...) {
		result.Content = append(result.Content, proto.TextResult(hint.Text, false).Content...)
	}
	for _, msg := range append(decision.EmitMessages, after.EmitMessages...) {
		result.Content = append(result.Content, proto.TextResult(msg.Summary, false).Content...)
	}
	return result
}

func init() {
	nodeRPC(proto.MethodBackgroundTaskStop, (*Node).stopRuntimeBackgroundTask)
	nodeRPC(proto.MethodAckTurns, (*Node).ackTurns)
}

func (n *Node) ackTurns(ctx context.Context, ack proto.TurnAck) (json.RawMessage, error) {
	row, h, ok := n.runtimes.rowOf(ack.SessionID)
	if !ok || row.TurnReceipts() == nil || ack.Cursor <= 0 || ack.NativeID == "" {
		return nil, &rpc.Error{Code: proto.CodeNotFound}
	}
	return runtimePeerCall(ctx, h, proto.MethodAckTurns, ack)
}

func (n *Node) stopRuntimeBackgroundTask(ctx context.Context, p proto.BackgroundTaskStopParams) (json.RawMessage, error) {
	if !runtime.ValidBackgroundTaskStop(p) {
		return nil, &rpc.Error{Code: proto.CodeNotFound}
	}
	h, _, _ := n.runtimes.belongs(p.SessionID)
	if h == nil {
		return nil, &rpc.Error{Code: proto.CodeNotFound}
	}
	return runtimePeerCall(ctx, h, proto.MethodBackgroundTaskStop, map[string]any{"session_id": p.SessionID, "task_id": p.TaskID})
}

// Call stamps commands for verified runner connections at the last host
// boundary. Avoid changing a caller's arguments when a launch is retried.
func (h *runtimeConn) Call(ctx context.Context, method string, params, out any) error {
	if h.coordinator != nil && harness.NativeMutation(method) {
		var id string
		switch request := params.(type) {
		case map[string]any:
			session, _ := request["session_id"].(string)
			resume, _ := request["resume_session_id"].(string)
			id = harness.MutationID(method, session, resume)
		case assistantwire.PrepareToolsRequest:
			id = request.SessionID
		default:
			return &rpc.Error{Code: "invalid_request"}
		}
		if id != "" {
			h.mu.Lock()
			enabled := h.hello.OwnershipEpoch
			if _, listed := h.rowIndex[id]; !listed {
				for i := range h.sessions {
					row := &h.sessions[i]
					if slices.Contains(row.Aliases(), id) || h.codexThreads[row.SessionID] == id {
						id = row.SessionID
						break
					}
				}
			}
			h.mu.Unlock()
			epoch, done, err := h.coordinator.Admit(ctx, id, genRunner{h: h})
			if err != nil {
				return rpc.NotSent(err)
			}
			defer done()
			if enabled {
				switch request := params.(type) {
				case map[string]any:
					fields := maps.Clone(request)
					fields["ownership_epoch"] = epoch
					params = fields
				case assistantwire.PrepareToolsRequest:
					params = struct {
						assistantwire.PrepareToolsRequest
						Ownership int64 `json:"ownership_epoch"`
					}{request, epoch}
				}
			}
		}
	}
	return h.peer.Call(ctx, method, params, out)
}
