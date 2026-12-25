package conversation

import (
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// OutboundRelay owns the send and the durable queue entry for one relay intent.
type OutboundRelay interface {
	TrySend(context.Context) (queueable bool, err error)
	QueueSend(ctx context.Context, rateLimited bool) (waiting int)
}

// SendRelay applies the admission decision and reports the delivery state to the caller.
func (d *Domain) SendRelay(ctx context.Context, target proto.Session, suffix string, admission RelayAdmission, relay OutboundRelay) (text, state string, err error) {
	if !admission.Due.IsZero() {
		n := relay.QueueSend(ctx, true)
		if n == 0 {
			return "", "", errors.New("not sent: the relay queue could not be read; try again shortly")
		}
		at := admission.Due.In(d.catalog.ConversationLocation(ctx))
		return fmt.Sprintf("Queued for %q: %d %s in the last %d minutes already (at most %d). It goes in at about %s (in %d min), once, after what waits before it (%d waiting); no need to send it again.%s",
			target.Title, admission.Count, admission.What, int(RelayWindow.Minutes()), admission.Limit, at.Format("15:04"), int(math.Ceil(admission.Due.Sub(d.now()).Minutes())), n, suffix), "waiting", nil
	}
	queueable, err := relay.TrySend(ctx)
	if err == nil {
		return fmt.Sprintf("Sent to 「%s」 (%s).%s", target.Title, target.SessionID, suffix), "delivered", nil // i18n-ignore: preserve the receipt’s bracket punctuation
	}
	if !queueable {
		return "", "", err
	}
	n := relay.QueueSend(ctx, false)
	if n == 0 {
		return "", "", err
	}
	return fmt.Sprintf("%q could not take the message now (%v): it is queued (%d waiting) and goes in once it can.%s", target.Title, err, n, suffix), "waiting", nil
}
