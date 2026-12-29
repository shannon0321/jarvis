package peera2a

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/shannon0321/jarvis/server/internal/a2aengine"
	"github.com/shannon0321/jarvis/server/internal/a2awire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

// The engine's bindings for external peers. A post of a claimed task carries the claim in its context, so the binding
// works on the row and peer the claim read.

type claimKey struct{}

type claimed struct {
	row  managerstore.PeerTask
	peer managerstore.A2APeer
}

func withClaim(ctx context.Context, r managerstore.PeerTask, p managerstore.A2APeer) context.Context {
	return context.WithValue(ctx, claimKey{}, claimed{r, p})
}

func claimFrom(ctx context.Context) (claimed, bool) {
	c, ok := ctx.Value(claimKey{}).(claimed)
	return c, ok
}

var errNoClaim = errors.New("a2a: the binding was called without a claimed task")

// pushBinding is persona-push-v1: the original HTTP push, unchanged.
type pushBinding struct{ d *Domain }

func (pushBinding) Name() a2awire.Binding { return a2awire.BindingPersonaPush }

func (b pushBinding) Deliver(ctx context.Context, _ a2aengine.Envelope) (a2aengine.Outcome, error) {
	c, ok := claimFrom(ctx)
	if !ok {
		return a2aengine.Outcome{}, errNoClaim
	}
	return b.d.pushTask(ctx, c.row, c.peer), nil
}

// standardBinding is standard-a2a-v1: SendMessage (or SendStreamingMessage) to the peer's approved interface.
type standardBinding struct{ d *Domain }

func (standardBinding) Name() a2awire.Binding { return a2awire.BindingStandardA2A }

func (b standardBinding) Deliver(ctx context.Context, env a2aengine.Envelope) (a2aengine.Outcome, error) {
	c, ok := claimFrom(ctx)
	if !ok {
		return a2aengine.Outcome{}, errNoClaim
	}
	return b.d.sendStandard(ctx, c.row, c.peer, env.Message), nil
}

// leaseBinding is reverse-pull-lease: the task waits until the peer's agent pulls it.
type leaseBinding struct{ d *Domain }

func (leaseBinding) Name() a2awire.Binding { return a2awire.BindingReversePullLease }

func (leaseBinding) Deliver(_ context.Context, env a2aengine.Envelope) (a2aengine.Outcome, error) {
	return a2aengine.Outcome{State: "queued", TaskID: env.Message.TaskID}, nil
}

// auditor keeps the engine's audit in the store.
type auditor struct{ d *Domain }

func (a auditor) Audit(ctx context.Context, r a2aengine.AuditRecord) error {
	st, err := a.d.store()
	if err != nil {
		return err
	}
	return st.AddA2AAudit(ctx, managerstore.A2AAudit{At: r.At, EnvelopeID: r.EnvelopeID, Binding: r.Binding,
		TrustZone: r.TrustZone, From: r.From, To: r.To, MessageID: r.MessageID, TaskID: r.TaskID, Parts: r.Parts,
		Bytes: r.Bytes, Verdict: r.Verdict, Outcome: r.Outcome, Error: r.Error})
}

// auditKeep is how long the audit keeps an exchange.
const auditKeep = 30 * 24 * time.Hour

// Dispatch carries an exchange between the owner's own sessions (the internal runtime binding, whose delivery is
// b) through the engine: the audit sees it as it sees every other.
func (d *Domain) Dispatch(ctx context.Context, b a2aengine.Binding, env a2aengine.Envelope) (a2aengine.Outcome, error) {
	if env.ID == "" {
		env.ID = "env_" + d.random(8)
	}
	return d.engine.DispatchWith(ctx, b, env)
}

// auditOf is the audit record of an envelope the engine did not carry itself (a pull).
func auditOf(env a2aengine.Envelope, outcome string) a2aengine.AuditRecord {
	return a2aengine.AuditRecord{At: env.At, EnvelopeID: env.ID, Binding: string(env.Binding), TrustZone: string(env.TrustZone),
		From: env.From, To: env.To, MessageID: env.Message.MessageID, TaskID: env.Message.TaskID,
		Parts: len(env.Message.Parts), Bytes: a2aengine.Size(env.Message), Outcome: outcome}
}

func bindingOf(p managerstore.A2APeer) string {
	if p.Binding == "" {
		return string(a2awire.BindingPersonaPush)
	}
	return p.Binding
}

func zoneOf(p managerstore.A2APeer) a2awire.TrustZone {
	if z := a2awire.TrustZone(p.TrustZone); z.Valid() {
		return z
	}
	return a2awire.TrustExternal
}

func decodeV1(p managerstore.A2APeer) peerV1 {
	var v peerV1
	_ = json.Unmarshal(p.V1, &v)
	return v
}

// messages are the A2A messages Persona sent for a task, oldest first.
func messages(r managerstore.PeerTask) []a2awire.Message {
	var out []a2awire.Message
	_ = json.Unmarshal(r.Messages, &out)
	return out
}

// envelope is the engine's envelope of a task's latest message to its peer.
func (d *Domain) envelope(r managerstore.PeerTask, p managerstore.A2APeer) a2aengine.Envelope {
	msgs := messages(r)
	msg := a2aengine.UserMessage("", r.ContextID, r.ID, r.Instruction, r.Input, r.SkillHint)
	if len(msgs) > 0 {
		msg = msgs[len(msgs)-1]
	}
	from := "persona"
	if r.SessionID != "" {
		from = r.MachineID + "/" + r.SessionID
	}
	return a2aengine.Envelope{ID: r.ID + "#" + itoa(r.Attempt), From: from, To: a2awire.PeerPrefix + r.PeerID,
		Binding: a2awire.Binding(bindingOf(p)), TrustZone: zoneOf(p), Message: msg, SkillHint: r.SkillHint}
}

// viewV1 fills a peer's A2A v1.0 view from its row: everything but its credentials and its lease queue, which
// peerView reads.
func viewV1(out *Peer, p managerstore.A2APeer) {
	if !standard(out.Binding) {
		return
	}
	v := decodeV1(p)
	out.InterfaceURL, out.ProtocolBinding = p.EndpointURL, v.ProtocolBinding
	out.CardSHA256, out.ApprovedSHA256 = p.CardSHA256, p.ApprovedSHA256
	out.JWS = &JWSSummary{Mode: p.JWSMode, Status: v.JWSStatus, KID: v.JWSKID, Thumbprint: v.JWSThumbprint,
		PinnedThumbprint: p.PinnedThumbprint, Error: v.JWSError}
	out.Review = &ReviewSummary{State: p.ReviewState, Changed: v.ReviewChanged, DetectedAt: v.ReviewDetectedAt}
	if card, ok := approvedCard(p); ok {
		out.Skills = skillSummaries(card)
		out.SecuritySchemes = schemeSummaries(card)
	}
}

// peerView is a peer as the API shows it, with its credentials' summaries and its lease queue.
func (d *Domain) peerView(ctx context.Context, st Store, p managerstore.A2APeer) Peer {
	out := toPeer(p)
	switch {
	case standard(out.Binding):
		creds, err := st.A2ACredentials(ctx, p.ID)
		if err != nil {
			d.logf("a2a: read the credentials of %s: %v", p.ID, err)
		}
		for _, c := range creds {
			out.Credentials = append(out.Credentials, credentialSummary(c, p.EndpointURL))
		}
	case leased(out.Binding):
		n, err := st.ActiveLeases(ctx, p.ID, d.now())
		if err != nil {
			d.logf("a2a: count the leases of %s: %v", p.ID, err)
		}
		waiting, _ := st.PeerTasks(ctx, managerstore.PeerTaskFilter{PeerID: p.ID, States: []string{StatePending}, Limit: 500})
		out.Lease = &LeaseSummary{Scope: "a2a.lease:" + p.ID, ActiveLeases: n, Waiting: len(waiting),
			LastPullAt: decodeV1(p).LastPullAt}
	}
	return out
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
