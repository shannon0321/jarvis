package peera2a

// The owner's lifecycle hooks over the registered Agents (hookwire A2ASend and A2AReceived). A task's words meet the
// A2ASend rules before it is made, and a report's words meet the A2AReceived rules before it is recorded: both
// outside a transaction, and once for each.

import (
	"bytes"
	"context"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/a2acard"
	"github.com/shannon0321/jarvis/server/internal/a2aengine"
	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

// Hooks are the owner's lifecycle hooks as the peers put their exchanges to them. (machine, session) is the
// conversation that delegates, "" when none does. fits says whether rewritten words can be taken.
type Hooks interface {
	// Send returns what to send of a new task's words, as written or as a rule rewrote them; the error is why nothing
	// is sent.
	Send(ctx context.Context, machine, session string, p hookwire.A2APayload, fits func(string) bool) (string, error)
	// Admit returns what to keep of a report's words; the error is why the report is refused.
	Admit(ctx context.Context, machine, session string, cause hookwire.CausalContext, p hookwire.A2APayload,
		fits func(string) bool) (string, error)
}

// judgeSend puts the words of the new task req, from o, to the A2ASend rules.
func (d *Domain) judgeSend(ctx context.Context, o Origin, req DelegateRequest) (string, error) {
	p := hookwire.A2APayload{PeerKind: hookwire.PeerExternal, PeerID: req.PeerID, Intent: req.Intent, Text: req.Instruction}
	if string(req.Input) != "{}" {
		p.OtherText = []string{string(req.Input)}
	}
	words, err := d.deps.Hooks.Send(ctx, o.MachineID, o.SessionID, p, func(s string) bool {
		return utf8.RuneCountInString(s) <= maxInstruction && !strings.ContainsRune(s, 0)
	})
	return strings.TrimSpace(strings.ReplaceAll(words, "\r\n", "\n")), err
}

// admit puts what a registered Agent says about task r to the A2AReceived rules and returns what to keep of words.
// Whatever a peer says is untrusted, and work a rule may make no more of (dispatch generation 1).
func (d *Domain) admit(ctx context.Context, r managerstore.PeerTask, words string, other []string) (string, error) {
	cause := hookwire.CausalContext{RootID: "xa2a-" + r.ID, DispatchGen: 1, Trust: hookwire.TrustExternalUntrusted}
	words, err := d.deps.Hooks.Admit(ctx, r.MachineID, r.SessionID, cause, hookwire.A2APayload{PeerKind: hookwire.PeerExternal,
		PeerID: r.PeerID, Intent: r.Intent, Text: words,
		OtherText: slices.DeleteFunc(other, func(s string) bool { return strings.TrimSpace(s) == "" })},
		func(s string) bool { return len(s) <= maxBodyRead && !strings.ContainsRune(s, 0) })
	if err != nil {
		return "", newError(http.StatusForbidden, CodeRefused, err.Error())
	}
	return words, nil
}

// admitCallback puts the words of rep, a report on task r, to the A2AReceived rules and writes in it what they keep.
// The words are its summary, or its error when it has no summary; the rest it says goes beside them.
func (d *Domain) admitCallback(ctx context.Context, r managerstore.PeerTask, rep *Report) error {
	words, other := &rep.Summary, []string{rep.Error}
	if strings.TrimSpace(rep.Summary) == "" && strings.TrimSpace(rep.Error) != "" {
		words, other = &rep.Error, nil
	}
	if out := bytes.TrimSpace(rep.Output); len(out) > 0 && string(out) != "{}" && string(out) != "null" {
		other = append(other, string(out))
	}
	text, err := d.admit(ctx, r, *words, other)
	if err != nil {
		return err
	}
	*words = text
	return nil
}

// admitLease puts the words of a leased agent's report on task id to the A2AReceived rules and writes in req what they
// keep: its status message, or what its artifacts say when it completes with none. A report the task would not take
// is refused here or by Report, unjudged.
func (d *Domain) admitLease(ctx context.Context, id string, peer func(string) bool, req *a2awire.LeaseReportRequest) error {
	if d.deps.Hooks == nil || !req.Status.State.Known() || req.Status.State == a2awire.TaskStateUnspecified ||
		len(req.Artifacts) > maxReportParts {
		return nil
	}
	st, err := d.store()
	if err != nil {
		return err
	}
	var r managerstore.PeerTask
	if err := st.PeerA2ATransaction(ctx, func(tx *managerstore.PeerA2ATx) error {
		var err error
		r, err = leasedTask(ctx, tx, id, peer, req.LeaseID, d.now(), false)
		return err
	}); err != nil || Final(r.State) {
		return err
	}
	words := ""
	if m := req.Status.Message; m != nil {
		words = a2acard.CleanText(a2aengine.PartsText(m.Parts))
	}
	var other []string
	for _, a := range req.Artifacts {
		other = append(other, a2acard.CleanText(a2aengine.PartsText(a.Parts)))
	}
	if words == "" && stateOf(req.Status.State) == StateCompleted {
		words = artifactText(req.Artifacts)
	}
	text, err := d.admit(ctx, r, words, other)
	if err != nil || text == words {
		return err
	}
	req.Status.Message = &a2awire.Message{MessageID: "msg_" + d.random(8), ContextID: r.ContextID, TaskID: r.ID,
		Role: a2awire.RoleAgent, Parts: []a2awire.Part{a2awire.TextPart(text)}}
	return nil
}
