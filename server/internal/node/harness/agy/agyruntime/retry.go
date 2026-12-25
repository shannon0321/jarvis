package agyruntime

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const turnUnobserved = "agy_turn_unobserved"

// promptRefusal is the reason of the CLI's refusal of a prompt, without the
// "Can't add this prompt to session <id>: " the CLI puts before it.
func promptRefusal(message string) string {
	if rest, prefixed := strings.CutPrefix(message, "Can't add this prompt to session "); prefixed {
		if _, reason, found := strings.Cut(rest, ": "); found {
			return reason
		}
	}
	return message
}

// refusalIs matches the native refusal reason, with or without its leading
// article and its advice, only at the ACP boundary.
func refusalIs(message, reason, advice string) bool {
	message = strings.TrimPrefix(promptRefusal(message), "the ")
	return message == reason || message == reason+"; "+advice
}

// A running prompt can briefly refuse another input while a child is asking.
func waitingForAnswer(message string) bool {
	return refusalIs(message, "running prompt is waiting for a permission or question answer",
		"answer it or send session/cancel, then send this prompt again")
}

// A cancelled prompt refuses another input until it has ended.
func beingCancelled(message string) bool {
	return refusalIs(message, "running prompt is being cancelled", "wait for it to finish, then send this prompt again")
}

// transientRefusal is a refusal of input the CLI takes once the running
// prompt's approval is answered or its cancellation ends, delivering nothing.
func transientRefusal(err error) (refusal *acp.Error, waiting bool) {
	if !errors.As(err, &refusal) || refusal.Code != acp.CodeInternal || !deliveredNone(refusal) {
		return nil, false
	}
	switch {
	case waitingForAnswer(refusal.Message):
		return refusal, true
	case beingCancelled(refusal.Message):
		return refusal, false
	}
	return nil, false
}

// deliveredNone: the refusal says nothing of delivery, or that none happened.
func deliveredNone(refusal *acp.Error) bool {
	var data struct{ Delivered string }
	return len(refusal.Data) == 0 || json.Unmarshal(refusal.Data, &data) == nil && (data.Delivered == "" || data.Delivered == "none")
}

// nativeSendFailure reports what became of input the CLI did not accept: an
// error reply means the CLI refused it, anything else leaves its fate unknown.
func nativeSendFailure(err error) error {
	if errors.Is(err, acp.ErrUnwritten) {
		return &rpc.Error{Code: "unavailable", Message: err.Error(), Data: []byte(`{"delivered":"none"}`)}
	}
	var refusal *acp.Error
	if errors.As(err, &refusal) {
		code := "invalid_argument"
		switch refusal.Code {
		case acp.CodeAuthRequired:
			code = proto.TurnErrorNotLoggedIn
		case acp.CodeNotFound:
			code = "not_found"
		case acp.CodeInternal:
			code = "failed_precondition"
			if waitingForAnswer(refusal.Message) || beingCancelled(refusal.Message) {
				if !deliveredNone(refusal) {
					return &rpc.Error{Code: assistantwire.CodeDeliveryUnknown, Message: refusal.Message, Data: []byte(`{"delivered":"unknown"}`)}
				}
				code = assistantwire.CodeConversationBusy
				if waitingForAnswer(refusal.Message) {
					code = proto.CodeInteractionPending
				}
			}
		}
		return &rpc.Error{Code: code, Message: refusal.Message, Data: []byte(`{"delivered":"none"}`)}
	}
	return &rpc.Error{Code: assistantwire.CodeDeliveryUnknown, Message: err.Error(), Data: []byte(`{"delivered":"unknown"}`)}
}
