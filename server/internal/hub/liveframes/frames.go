// Package liveframes encodes one live observation for subscribers at different positions.
package liveframes

import (
	"cmp"
	"encoding/json"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type Observation struct {
	machine, session, previous, text string
	whole, initial, suffix           [][]byte
	anchor                           proto.LiveAnchor
	phase                            string
}

func New(machine, session, previous, text string) *Observation {
	return FromDelta(machine, previous, proto.SessionTextDelta{SessionID: session, Text: text})
}

func FromDelta(machine, previous string, delta proto.SessionTextDelta) *Observation {
	phase := ""
	if delta.Phase == proto.TurnPhaseThinking {
		phase = delta.Phase
	}
	return &Observation{machine: machine, session: delta.SessionID, previous: previous, text: delta.Text, anchor: delta.LiveAnchor, phase: phase}
}

func (o *Observation) Thinking() bool { return o.phase == proto.TurnPhaseThinking }

func (o *Observation) Frames(patches bool, before string) [][]byte {
	if !patches {
		if o.whole == nil {
			frame, _ := json.Marshal(struct {
				Machine string `json:"machine_id"`
				Session string `json:"session_id"`
				Text    string `json:"text"`
				Type    string `json:"type"`
				Phase   string `json:"phase,omitempty"`
			}{o.machine, o.session, o.text, "delta", o.phase})
			o.whole = [][]byte{frame}
		}
		return o.whole
	}
	parts := &o.initial
	if before != "" && before == o.previous {
		parts = &o.suffix
	} else {
		before = ""
	}
	if *parts == nil {
		for patch := range proto.TextPatches(before, o.text) {
			frame, _ := json.Marshal(proto.SessionTextPatch{Type: "text_patch", MachineID: o.machine, SessionID: o.session, Phase: o.phase, TextPatch: patch, LiveAnchor: o.anchor})
			*parts = append(*parts, frame)
		}
	}
	return *parts
}

func Keep(kept map[[2]string]proto.SessionTextDelta, key [2]string, delta proto.SessionTextDelta) map[[2]string]proto.SessionTextDelta {
	if delta.Text == "" && delta.Turn == 0 {
		delete(kept, key)
		return kept
	}
	if kept == nil {
		kept = map[[2]string]proto.SessionTextDelta{}
	}
	kept[key] = delta
	return kept
}

func Replace(kept map[[2]string]proto.SessionTextDelta, key [2]string, delta proto.SessionTextDelta) (map[[2]string]proto.SessionTextDelta, *Observation) {
	previous := kept[key]
	if stale(previous, delta) {
		return kept, nil
	}
	if !sameTurn(previous, delta) {
		previous.Text = ""
	} else if delta.InputSeq == 0 && delta.NativeInputID != "" && previous.NativeInputID == delta.NativeInputID {
		delta.InputSeq = previous.InputSeq
	}
	if (previous.Phase == proto.TurnPhaseThinking) != (delta.Phase == proto.TurnPhaseThinking) {
		previous.Text = ""
	}
	return Keep(kept, key, delta), FromDelta(key[0], previous.Text, delta)
}

func Retirement(items []proto.Item, previous proto.SessionTextDelta, session string) (proto.SessionTextDelta, bool) {
	turn := InputFence(items, previous)
	if turn == 0 {
		return proto.SessionTextDelta{}, false
	}
	anchor := proto.LiveAnchor{Turn: turn}
	if previous.InputSeq != 0 || previous.NativeInputID != "" {
		anchor = previous.LiveAnchor
		anchor.Rev = ^uint32(0)
	}
	return proto.SessionTextDelta{SessionID: session, LiveAnchor: anchor}, true
}

type Input struct {
	Seq             uint32
	ID              string
	ClientMessageID string
}

type Inputs map[[2]string]Input

func (in Input) Bind(delta proto.SessionTextDelta) proto.SessionTextDelta {
	if delta.InputSeq == 0 && delta.NativeInputID != "" && in.Seq != 0 && (strings.HasPrefix(in.ID, delta.NativeInputID+"#") ||
		delta.ClientMessageID != "" && delta.ClientMessageID == in.ClientMessageID) {
		delta.InputSeq = in.Seq
	}
	return delta
}

func inputSeq(delta proto.SessionTextDelta) uint32 {
	if delta.NativeInputID != "" {
		return delta.InputSeq
	}
	return cmp.Or(delta.InputSeq, delta.Turn)
}

// Replay also permits an older anchored reply whose transcript closeout has not arrived.
func (in Input) Replay(delta proto.SessionTextDelta) bool {
	return delta.Text != "" && (in.Seq == 0 || inputSeq(in.Bind(delta)) != 0)
}

func (in Input) Supersedes(delta, current proto.SessionTextDelta) bool {
	delta = in.Bind(delta)
	seq := inputSeq(delta)
	return seq != 0 && seq < in.Seq && (current.Text == "" || !sameTurn(current, delta))
}

func (in *Inputs) Remember(key [2]string, items []proto.Item) {
	for _, item := range items {
		if !ownerInput(item) || uint32(item.Seq) < (*in)[key].Seq {
			continue
		}
		if *in == nil {
			*in = make(Inputs)
		}
		(*in)[key] = Input{Seq: uint32(item.Seq), ID: item.ID, ClientMessageID: item.ClientMsgID}
	}
}

func (in *Inputs) Advance(kept map[[2]string]proto.SessionTextDelta, key [2]string, items []proto.Item) (proto.SessionTextDelta, bool) {
	before := (*in)[key]
	prior := before.Bind(kept[key])
	in.Remember(key, items)
	if delta, fenced := Retirement(items, prior, key[1]); fenced &&
		(prior.Text == "" || prior.Phase == proto.TurnPhaseThinking || containsReply(items, prior, (*in)[key].Seq)) {
		return delta, true
	}
	if prior.Text != "" && prior.Turn == 0 && (*in)[key].Seq > before.Seq {
		return proto.SessionTextDelta{SessionID: key[1]}, true
	}
	if prior.NativeInputID != "" {
		kept[key] = (*in)[key].Bind(prior)
	}
	return proto.SessionTextDelta{}, false
}

// A later input alone says nothing about whether an earlier live reply has landed.
func containsReply(items []proto.Item, prior proto.SessionTextDelta, next uint32) bool {
	reply := strings.TrimSpace(prior.Text)
	var words []string
	for _, item := range items {
		if seq := uint32(item.Seq); seq > inputSeq(prior) && seq < next &&
			item.Role == "assistant" && item.Kind == proto.KindText {
			text := strings.TrimSpace(item.Text)
			if strings.HasPrefix(text, reply) {
				return true
			}
			words = append(words, text)
		}
	}
	return strings.Contains(strings.Join(words, "\n\n"), reply)
}

func (in Inputs) Forget(machine string, kept map[[2]string]proto.SessionTextDelta, clear func([2]string)) {
	for key := range in {
		if key[0] == machine {
			delete(in, key)
		}
	}
	for key := range kept {
		if key[0] == machine {
			delete(kept, key)
			clear(key)
		}
	}
}

func (in Inputs) Remove(kept map[[2]string]proto.SessionTextDelta, key [2]string) {
	delete(in, key)
	delete(kept, key)
}

func ownerInput(item proto.Item) bool {
	return item.Seq > 0 && item.Role == "user" && !item.Queued && (item.Kind == proto.KindText || item.Kind == proto.KindImage)
}

// Publications suppresses a repeated delivery on the same subscriber
// stream. The sender advances in order and allows one outstanding end per
// session. Unnumbered frames belong to the legacy live stream.
type Publications map[[2]string]publication

type publication struct {
	epoch  int64
	native string
}

func (p *Publications) Accept(key [2]string, frame proto.TurnPublication) bool {
	if frame.Epoch == 0 || frame.NativeID == "" {
		return true
	}
	id := publication{frame.Epoch, frame.NativeID}
	if (*p)[key] == id {
		return false
	}
	if *p == nil {
		*p = make(Publications)
	}
	(*p)[key] = id
	return true
}

type Boundary struct {
	Type      string `json:"type"`
	MachineID string `json:"machine_id"`
	proto.TurnBoundary
}

// InputFence clears a previous exchange when a later owner input lands.
func InputFence(items []proto.Item, previous proto.SessionTextDelta) uint32 {
	input, matched := uint32(0), previous.InputSeq
	for _, item := range items {
		if ownerInput(item) {
			input = max(input, uint32(item.Seq))
			if (previous.ClientMessageID != "" && item.ClientMsgID == previous.ClientMessageID) ||
				(previous.NativeInputID != "" && strings.HasPrefix(item.ID, previous.NativeInputID+"#")) {
				matched = max(matched, uint32(item.Seq))
			}
		}
	}
	if previous.NativeInputID != "" {
		if matched == 0 || input <= matched {
			return 0
		}
		return input
	}
	if seq := inputSeq(previous); seq > 0 && input > seq {
		return input
	}
	return 0
}
