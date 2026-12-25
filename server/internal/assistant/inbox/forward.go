package inbox

import "context"

// Forwarding reads the Manager's to-do and Inbox projections for a delivery pass.
type Forwarding interface {
	ForwardEnabled(context.Context) bool
	OpenForwarding(context.Context) (ForwardBatch, []ForwardTask)
	NormalizeForwardURL(string) (canonical, kind string, ok bool)
}

// ForwardBatch keeps the item versions selected before delivery and finds a
// fresh destination when the send is ready.
type ForwardBatch interface {
	Messages() (messages []ForwardMessage, owner string, ownEmails []string)
	Target(todoID string) ForwardTarget
}

// ForwardTarget binds one open task to the Manager's Agent and supervisor transports.
type ForwardTarget interface {
	Deliver(context.Context, ForwardMessage, string, string, *ForwardReceipt) ForwardDelivery
	Record(context.Context, ForwardMessage, ForwardReceipt, string, bool)
}

type ForwardDelivery struct {
	Status, MachineID, SessionID, ClientMsgID, Reason string
	WasResume, CommitLedger, Uncertain                bool
}

// Forward sends eligible items to uniquely matched open tasks, recording the
// durable receipt before projecting delivery onto the Inbox and task.
func (d *Domain) Forward(ctx context.Context) {
	p := d.deps.Forwarding
	if p == nil || !p.ForwardEnabled(ctx) {
		return
	}
	batch, tasks := p.OpenForwarding(ctx)
	if len(tasks) == 0 {
		return
	}
	idx := newInboxForwardTodoIndex(p.NormalizeForwardURL)
	for _, task := range tasks {
		idx.add(task)
	}
	messages, owner, emails := batch.Messages()
	for _, message := range messages {
		if isSelfAuthoredInboxItem(message, owner, emails) {
			continue
		}
		match, ok := idx.match(message)
		if !ok {
			continue
		}
		if prior := message.Prior; prior != nil && prior.TodoID == match.todoID && TerminalForward(prior.Status) &&
			sameForwardVersion(message.Last, prior.Last) {
			continue
		}
		d.forwardMessage(ctx, batch, message, match)
	}
}

func sameForwardVersion(a, b string) bool { return a == "" || b == "" || a == b }

func (d *Domain) forwardMessage(ctx context.Context, batch ForwardBatch, message ForwardMessage, match todoForwardMatch) {
	claimed, pending, err := d.ClaimForward(ctx, message.ID, match.todoID, message.Last)
	if err != nil {
		d.deps.Logf("inbox: todo forward ledger check for %s -> %s: %v", message.ID, match.todoID, err)
		return
	}
	if !claimed {
		return
	}
	target := batch.Target(match.todoID)
	rec := ForwardReceipt{InboxItemID: message.ID, TodoID: match.todoID, Last: message.Last, CanonicalURL: match.canonicalURL}
	if target == nil {
		_ = d.FinishForward(ctx, rec, false)
		return
	}
	res := target.Deliver(ctx, message, match.canonicalURL, match.matchKind, pending)
	rec.Status, rec.MachineID, rec.SessionID = res.Status, res.MachineID, res.SessionID
	rec.ClientMsgID, rec.WasResume, rec.Reason = res.ClientMsgID, res.WasResume, res.Reason
	rec.ForwardedAt = d.deps.Clock.Now().UTC()
	if res.Uncertain {
		d.RecordUncertainForward(ctx, rec)
		return
	}
	if err := d.FinishForward(ctx, rec, res.CommitLedger); err != nil {
		return
	}
	target.Record(ctx, message, rec, match.matchKind, res.CommitLedger)
}
