package inputdelivery

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"

	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// Outcome describes what a held delivery attempt did on the target node.
type Outcome int

const (
	OutcomeDelivered   Outcome = iota
	OutcomeNotSent             // nothing written: it waits again
	OutcomeBusy                // the session was busy and wrote nothing: wait until idle
	OutcomeRefused             // the node refused it, nothing typed
	OutcomeUnclear             // it may have arrived: never sent again by itself
	OutcomeEchoUnknown         // the guarded retry lacks negative evidence: left to the owner
	OutcomeSignedOut           // its sending credential was revoked
)

// ClassifyOutcome maps a node call error into a held delivery outcome and clipped refusal reason.
func ClassifyOutcome(err error, notWritten, echoUnsupported bool) (Outcome, string) {
	if err == nil {
		return OutcomeDelivered, ""
	}
	if notWritten || PendingRefusal(err) {
		return OutcomeNotSent, ""
	}
	if BusyRefusal(err) {
		return OutcomeBusy, ""
	}
	if echoUnsupported {
		return OutcomeEchoUnknown, ""
	}
	var re *rpc.Error
	if !errors.As(err, &re) {
		return OutcomeUnclear, ""
	}
	var data struct {
		Delivered string `json:"delivered"`
	}
	_ = json.Unmarshal(re.Data, &data)
	switch {
	case re.Code == proto.CodeEchoUnconfirmed:
		return OutcomeEchoUnknown, ""
	case data.Delivered == "unknown", re.Code == devicewire.CodeNodeClosed, re.Code == devicewire.CodeDeadline:
		return OutcomeUnclear, ""
	case re.Code == "" && (re.Message == rpc.ErrClosed.Error() || re.Message == context.DeadlineExceeded.Error() ||
		re.Message == context.Canceled.Error()):
		return OutcomeUnclear, ""
	}
	return OutcomeRefused, textfmt.Clip(textfmt.OneLine(cmp.Or(re.Message, re.Code)), 300)
}
