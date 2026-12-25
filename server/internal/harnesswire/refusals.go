// Package harnesswire is what a sender and the node's CLI drivers agree on about a message that a driver refused: what
// becomes of it.
package harnesswire

import (
	"sort"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// An adapter that refuses a send without delivering it answers one of the canonical codes below (rpc.Error.Code, with
// {"delivered":"none"}), never the CLI's own words: its native refusal text is matched once, at its protocol boundary.
// The code alone says what becomes of the message, for the relay book, the held queue and the apps alike.

// SendRefusal is what the sender does with a send an agent refused without delivering it.
type SendRefusal string

const (
	// FailSend: the sender is told.
	FailSend SendRefusal = ""
	// HoldSend: the message waits until what refused it ends (an owner's card, the running turn, a compaction) and goes
	// again.
	HoldSend SendRefusal = "hold"
	// RetrySend: the message goes again shortly; the agent's side is restarting, reconnecting or handing over.
	RetrySend SendRefusal = "retry"
)

var sendRefusals = map[string]SendRefusal{
	proto.CodeInteractionPending:       HoldSend,
	assistantwire.CodeConversationBusy: HoldSend,
	"adapter_busy":                     HoldSend,
	"compacting":                       HoldSend,
	"runtime_away":                     RetrySend,
	"handover":                         RetrySend,
	"node_restarting":                  RetrySend,
	"assistant_control_failed":         RetrySend,
	"adapter_timeout":                  RetrySend,
	"adapter_unavailable":              RetrySend,
	"adapter_revision_mismatch":        RetrySend,
	devicewire.CodeDeadline:            RetrySend,
}

// SendRefusalOf is what the sender does with a send refused with code.
func SendRefusalOf(code string) SendRefusal { return sendRefusals[code] }

// WaitingRefusals are the codes whose message goes again later (held or retried), sorted.
func WaitingRefusals() []string {
	codes := make([]string, 0, len(sendRefusals))
	for code, action := range sendRefusals {
		if action != FailSend {
			codes = append(codes, code)
		}
	}
	sort.Strings(codes)
	return codes
}
