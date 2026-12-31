package rollover

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// MainHandoffKey is the setting key holding what a manually replaced main conversation left
// until the next main conversation consumes it.
const MainHandoffKey = "assistant.main_handoff"

// LegacyHandoff is the persisted handoff carried across manual /main/new and /main/clear transitions.
type LegacyHandoff[P any] struct {
	Rules     map[string]prompts.StandingRule `json:"rules,omitempty"`
	Rollover  bool                            `json:"rollover,omitempty"`
	From      string                          `json:"from"`
	MachineID string                          `json:"machine_id"`
	Until     time.Time                       `json:"until"`
	For       string                          `json:"for,omitempty"`
	Summary   string                          `json:"summary,omitempty"`
	Partial   bool                            `json:"partial,omitempty"`
	Recent    []struct {
		Role string `json:"role"`
		Text string `json:"text"`
	} `json:"recent,omitempty"`
	Pick *P `json:"pick,omitempty"`
}

// StartDeliveryKey binds a direct start to the old handoff.
func (h LegacyHandoff[P]) StartDeliveryKey() string {
	return fmt.Sprintf("start:%s/%x", h.From, sha256.Sum256([]byte(h.MachineID+"\x00"+h.Until.String())))
}

// SeedStore optionally persists pending rollover seeds across manager restarts before turn 1.
type SeedStore interface {
	Setting(ctx context.Context, key string, out any) (bool, error)
	PutSetting(ctx context.Context, key string, value any) error
}

// LegacyBook owns persisted compatibility data for manual replacements and v1 cutovers.
type LegacyBook[P any] struct {
	Mu       sync.Mutex
	handoff  LegacyHandoff[P]
	seeds    map[string]string
	attempts map[string]string // Used when a manager has no settings store.
	inFlight map[string]bool
}

// Read returns the stored handoff, dropping verbatim content if the source conversation is no longer available.
func (b *LegacyBook[P]) Read(ctx context.Context, st SeedStore, available func(context.Context, string, string) error) (LegacyHandoff[P], error) {
	if st != nil {
		var h LegacyHandoff[P]
		if _, err := st.Setting(ctx, MainHandoffKey, &h); err != nil {
			return LegacyHandoff[P]{}, err
		}
		if h.From != "" && available != nil && available(ctx, h.MachineID, h.From) != nil {
			return LegacyHandoff[P]{Pick: h.Pick}, nil
		}
		return h, nil
	}
	return b.handoff, nil
}

// Save persists h into st or keeps it in memory when st is nil.
func (b *LegacyBook[P]) Save(ctx context.Context, st SeedStore, h LegacyHandoff[P]) error {
	if st != nil {
		return st.PutSetting(ctx, MainHandoffKey, h)
	}
	b.handoff = h
	return nil
}

// DropCarriedPick clears the carried model pick from h and saves it. Caller holds b.Mu.
func (b *LegacyBook[P]) DropCarriedPick(ctx context.Context, st SeedStore, h LegacyHandoff[P], logf func(string, ...any)) {
	h.Pick = nil
	if err := b.Save(ctx, st, h); err != nil && logf != nil {
		logf("assistant: drop the cleared main conversation's model pick: %v", err)
	}
}

// RenderLegacyHandoff formats a legacy main handoff ahead of text.
func RenderLegacyHandoff[P any](h LegacyHandoff[P], loc *time.Location, text string) string {
	if loc == nil {
		loc = time.UTC
	}
	hp := prompts.MainHandoff{FromID: h.From, Summary: h.Summary, Text: text, Until: h.Until.In(loc).Format("Jan 2 15:04")}
	for _, t := range h.Recent {
		hp.Recent = append(hp.Recent, prompts.HandoffTurn{Role: t.Role, Text: t.Text})
	}
	return prompts.RenderMainHandoff(hp)
}

const (
	seedSettingKey     = "assistant.rollover_seeds"
	deliverySettingKey = "assistant.legacy_handoff_deliveries"
)

// Seed reads a v1 checkpoint without acknowledging it. Caller holds b.Mu.
func (b *LegacyBook[P]) Seed(ctx context.Context, st SeedStore, session string) (string, error) {
	if b.seeds == nil {
		seeds := map[string]string{}
		if st != nil {
			if _, err := st.Setting(ctx, seedSettingKey, &seeds); err != nil {
				return "", err
			}
		}
		if seeds == nil {
			seeds = map[string]string{}
		}
		b.seeds = seeds
	}
	return b.seeds[session], nil
}

// SaveSeed persists the original v1 session-to-seed representation. Caller holds b.Mu.
func (b *LegacyBook[P]) SaveSeed(ctx context.Context, st SeedStore, session, seed string) error {
	if _, err := b.Seed(ctx, st, session); err != nil {
		return err
	}
	seeds := maps.Clone(b.seeds)
	if seed == "" {
		delete(seeds, session)
	} else {
		seeds[session] = seed
	}
	if st != nil {
		if err := st.PutSetting(ctx, seedSettingKey, seeds); err != nil {
			return err
		}
	}
	b.seeds = seeds
	return nil
}

// withLegacySeed prefixes a first input with the saved checkpoint.
func withLegacySeed(text, seed string) string {
	if seed == "" {
		return text
	}
	if strings.TrimSpace(text) == "" {
		return seed
	}
	return seed + "\n\n" + text
}

func (b *LegacyBook[P]) deliveries(ctx context.Context, st SeedStore) (map[string]string, error) {
	if st == nil && b.attempts != nil {
		return b.attempts, nil
	}
	pending := map[string]string{}
	if st != nil {
		if _, err := st.Setting(ctx, deliverySettingKey, &pending); err != nil {
			return nil, err
		}
	}
	return pending, nil
}

func (b *LegacyBook[P]) saveDeliveries(ctx context.Context, st SeedStore, pending map[string]string) error {
	if st != nil {
		return st.PutSetting(ctx, deliverySettingKey, pending)
	}
	b.attempts = pending
	return nil
}

// ClaimDelivery records an input before dispatch. Caller holds b.Mu.
func (b *LegacyBook[P]) ClaimDelivery(ctx context.Context, st SeedStore, key, input string) (string, error) {
	pending, err := b.deliveries(ctx, st)
	if err != nil {
		return "", err
	}
	if prior := pending[key]; prior != "" {
		return prior, nil
	}
	pending[key] = input
	return "", b.saveDeliveries(ctx, st, pending)
}

// ReleaseDelivery releases a proven refusal or an acknowledged handoff whose data was cleared.
// Caller holds b.Mu.
func (b *LegacyBook[P]) ReleaseDelivery(ctx context.Context, st SeedStore, key string) error {
	pending, err := b.deliveries(ctx, st)
	if err != nil || pending[key] == "" {
		return err
	}
	delete(pending, key)
	return b.saveDeliveries(ctx, st, pending)
}

// PendingDelivery reports an unresolved start. Caller holds b.Mu.
func (b *LegacyBook[P]) PendingDelivery(ctx context.Context, st SeedStore, key string) (bool, error) {
	pending, err := b.deliveries(ctx, st)
	return pending[key] != "", err
}

// BoundHandoff reads the old record for an already started successor. Caller holds b.Mu.
func (b *LegacyBook[P]) BoundHandoff(ctx context.Context, st SeedStore, session string, available func(context.Context, string, string) error) (LegacyHandoff[P], error) {
	h, err := b.Read(ctx, st, available)
	if h.For != session {
		return LegacyHandoff[P]{}, err
	}
	return h, err
}

// LegacyInputTarget identifies the public session and whether it owns the manual handoff.
type LegacyInputTarget struct {
	Machine, Session string
	Manual           bool
}

// LegacyInputTransport writes and reconciles a first input against the physical session.
type LegacyInputTransport interface {
	Send(map[string]any) (json.RawMessage, error)
	Confirmed(context.Context, string) bool
	Refused(error) bool
}

// LegacyDeliveryUnknown reports an attempt whose receipt is still missing.
func LegacyDeliveryUnknown(ctx context.Context) error {
	return &rpc.Error{Code: assistantwire.CodeDeliveryUnknown, Message: i18n.T(i18n.From(ctx), "hub-send.lost_before"), Data: json.RawMessage(`{"delivered":"unknown"}`)}
}

// SendInput attaches the saved context at the physical write boundary.
func (b *LegacyBook[P]) SendInput(ctx context.Context, st SeedStore, target LegacyInputTarget, p map[string]any, transport LegacyInputTransport, loc *time.Location, available func(context.Context, string, string) error, logf func(string, ...any)) (json.RawMessage, bool, error) {
	delivery, err := b.prepareInput(ctx, st, target, p, loc, available)
	if err != nil {
		return nil, true, rpc.NotSent(err)
	}
	if !delivery.pending() {
		return nil, false, nil
	}
	settle := func(outcome legacyDisposition) {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if err := b.settleInput(cleanup, st, delivery, outcome); err != nil {
			logf("assistant: settle legacy handoff: %v", err)
		}
	}
	if delivery.Prior != "" {
		if delivery.InFlight {
			return nil, true, &rpc.Error{Code: assistantwire.CodeConversationBusy, Message: i18n.T(i18n.From(ctx), "assistant-conversation_segments.busy"), Data: json.RawMessage(`{"delivered":"none"}`)}
		}
		previous, hasClient := strings.CutPrefix(delivery.Prior, "client:")
		if hasClient && transport.Confirmed(ctx, previous) {
			settle(legacyAccepted)
			if delivery.Prior == delivery.identity {
				client, _ := p["client_msg_id"].(string)
				reply, _ := json.Marshal(map[string]any{"ok": true, "session_id": target.Session, "client_msg_id": client})
				return reply, true, nil
			}
		} else if delivery.Prior == delivery.identity {
			return nil, true, LegacyDeliveryUnknown(ctx)
		}
		// Independent inputs can still reach the peer while the first write is unresolved.
		out, err := transport.Send(p)
		return out, true, err
	}
	params := maps.Clone(p)
	params["text"] = delivery.Text
	out, sendErr := transport.Send(params)
	var reply struct {
		Queued bool `json:"queued"`
	}
	if sendErr == nil && len(out) > 0 {
		sendErr = json.Unmarshal(out, &reply)
	}
	switch {
	case sendErr == nil && !reply.Queued:
		settle(legacyAccepted)
	case transport.Refused(sendErr):
		settle(legacyRefused)
	default:
		settle(legacyUnconfirmed)
	}
	return out, true, sendErr
}

func inputIdentity(p map[string]any, text string) (string, error) {
	if client, _ := p["client_msg_id"].(string); client != "" {
		return "client:" + client, nil
	}
	body, err := json.Marshal([]any{p["once_id"], text, p["images"]})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("send:%x", sha256.Sum256(body)), nil
}

// legacyDelivery is a claimed input or an earlier attempt requiring reconciliation.
type legacyDelivery[P any] struct {
	Text, Prior           string
	InFlight              bool
	key, session, attempt string
	identity              string
	seed                  string
	handoff               LegacyHandoff[P]
}

func (d legacyDelivery[P]) pending() bool { return d.key != "" }

type legacyDisposition int

const (
	legacyUnconfirmed legacyDisposition = iota
	legacyRefused
	legacyAccepted
)

// prepareInput claims a handoff and renders its context. It releases the book before
// the caller writes to a peer.
func (b *LegacyBook[P]) prepareInput(ctx context.Context, st SeedStore, target LegacyInputTarget, p map[string]any, loc *time.Location, available func(context.Context, string, string) error) (legacyDelivery[P], error) {
	b.Mu.Lock()
	defer b.Mu.Unlock()
	seed, err := b.Seed(ctx, st, target.Session)
	if err != nil {
		return legacyDelivery[P]{}, err
	}
	var h LegacyHandoff[P]
	if target.Manual {
		h, err = b.BoundHandoff(ctx, st, target.Session, available)
		if err != nil {
			return legacyDelivery[P]{}, err
		}
	}
	if seed == "" && h.From == "" {
		return legacyDelivery[P]{}, nil
	}
	text, _ := p["text"].(string)
	identity, err := inputIdentity(p, text)
	if err != nil {
		return legacyDelivery[P]{}, err
	}
	key := "session:" + target.Machine + "/" + target.Session
	prior, err := b.ClaimDelivery(ctx, st, key, identity)
	if err != nil {
		return legacyDelivery[P]{}, err
	}
	if prior != "" {
		return legacyDelivery[P]{Prior: prior, InFlight: b.inFlight[key], key: key, session: target.Session, attempt: prior, identity: identity, seed: seed, handoff: h}, nil
	}
	if b.inFlight == nil {
		b.inFlight = map[string]bool{}
	}
	b.inFlight[key] = true
	if h.From != "" {
		text = RenderLegacyHandoff(h, loc, text)
	}
	return legacyDelivery[P]{Text: withLegacySeed(text, seed), key: key, session: target.Session, attempt: identity, seed: seed, handoff: h}, nil
}

// settleInput applies a receipt or releases a definitive refusal. Unknown outcomes
// retain both the context and the attempt across a Manager restart.
func (b *LegacyBook[P]) settleInput(ctx context.Context, st SeedStore, d legacyDelivery[P], outcome legacyDisposition) error {
	b.Mu.Lock()
	defer b.Mu.Unlock()
	if d.Prior == "" {
		delete(b.inFlight, d.key)
	}
	if outcome == legacyUnconfirmed {
		return nil
	}
	pending, err := b.deliveries(ctx, st)
	if err != nil || pending[d.key] != d.attempt {
		return err
	}
	if outcome == legacyAccepted {
		if h := d.handoff; h.From != "" {
			current, err := b.BoundHandoff(ctx, st, d.session, nil)
			if err != nil {
				return err
			}
			if current.From == h.From && current.Until.Equal(h.Until) {
				if err := b.Save(ctx, st, LegacyHandoff[P]{}); err != nil {
					return err
				}
			}
		}
		if d.seed != "" && b.seeds[d.session] == d.seed {
			if err := b.SaveSeed(ctx, st, d.session, ""); err != nil {
				return err
			}
		}
	}
	delete(pending, d.key)
	return b.saveDeliveries(ctx, st, pending)
}

// LegacySegmentPeer recognizes the v1 reply to the existing read-only capability RPC.
func LegacySegmentPeer(err error) bool {
	var reply *rpc.Error
	return errors.As(err, &reply) && reply.Message == "unknown method assistant.segment.check"
}
