package hub

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

// Push grading: when its switch is on, the hub delivers pushes by urgency instead of pushing
// everything. P0 still interrupts, P1 is held for the "Needs you" list / briefings, P2 stays silent, and the same
// related key may interrupt at most once in 12 hours. With the switch off (the default) every push goes out as before.

const (
	gradingSwitchSettingKey = "hub.ln_mode"

	// gradingDedupWindow: how long the same related key stays quiet after it pushed once.
	gradingDedupWindow = 12 * time.Hour
	// gradingConfigTTL bounds how often one Pusher asks the database for the switch while pushes keep coming.
	gradingConfigTTL = 15 * time.Second
)

// Why a push was held back.
const (
	interceptReasonP1    = "ln_p1_held"   // P1 while push grading is on: kept for the list / briefing
	interceptReasonP2    = "ln_p2_silent" // P2 while push grading is on: silent
	interceptReasonDedup = "ln_dedup_12h" // the same related key pushed within the last 12 hours
)

// pushPolicy says how urgent one alert push is and what it belongs to. The zero value is P1 with no related key.
type pushPolicy struct {
	level      string
	relatedKey string
	todoID     string
	machineID  string
	sessionID  string
	title      string
	body       string
	manager    string
}

// levelFor derives the urgency of a manager notification that named no level itself, from its kind.
func levelFor(kind, given string) string {
	if given != "" {
		return given
	}
	switch kind {
	case assistantwire.NotifyInput, assistantwire.NotifyDecide, assistantwire.NotifyReply:
		// A card or a decision: something only the owner can answer now.
		return assistantwire.LevelP0
	case assistantwire.NotifyDone:
		// A turn that finished: background news.
		return assistantwire.LevelP2
	default:
		// notify_user and the assistant's own alerts: worth knowing, not urgent.
		return assistantwire.LevelP1
	}
}

// pushGradingOn says whether the switch is on. It never waits on the database: the switch is read once at startup
// (loadPushGradingState), written through setPushGrading, and refreshed in the background when the cached answer is older than
// gradingConfigTTL (another hub process may have changed it). A database that does not answer keeps the last known answer,
// off before the first successful read, so an outage never turns filtering on by itself.
func (p *Pusher) pushGradingOn() bool {
	if p == nil {
		return false
	}
	p.gradingMu.Lock()
	defer p.gradingMu.Unlock()
	if p.store != nil && !p.gradingRefreshing && (p.gradingCached == nil || p.now().Sub(p.gradingCachedAt) >= gradingConfigTTL) {
		p.gradingRefreshing = true
		go p.refreshPushGrading(p.gradingVersion)
	}
	return p.gradingCached != nil && *p.gradingCached
}

// refreshPushGrading reads the switch from hub_settings into the cache (pushGradingOn starts it, one at a time). version is
// gradingVersion when it started: a setPushGrading meanwhile wins over what this read saw.
func (p *Pusher) refreshPushGrading(version uint64) {
	enabled, ok := p.readPushGrading()
	p.gradingMu.Lock()
	defer p.gradingMu.Unlock()
	p.gradingRefreshing = false
	if version != p.gradingVersion {
		return
	}
	if ok {
		p.gradingCached, p.gradingCachedAt = &enabled, p.now()
	} else if p.gradingCached != nil {
		p.gradingCachedAt = p.now() // keep the last answer; try again after another TTL
	}
}

// readPushGrading reads the switch; ok false when the database did not answer. No row is off.
func (p *Pusher) readPushGrading() (enabled, ok bool) {
	if p.store == nil {
		return false, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), p.storeTimeout)
	defer cancel()
	found, err := p.store.Setting(ctx, gradingSwitchSettingKey, &enabled)
	if err != nil {
		return false, false
	}
	return found && enabled, true
}

// setPushGrading writes the switch (hub_settings) and refreshes the cache immediately.
func (p *Pusher) setPushGrading(ctx context.Context, enabled bool) error {
	if p == nil || p.store == nil {
		return errors.New("push settings are not available")
	}
	ctx, cancel := context.WithTimeout(ctx, p.storeTimeout)
	defer cancel()
	if err := p.store.PutSetting(ctx, gradingSwitchSettingKey, enabled); err != nil {
		return err
	}
	p.gradingMu.Lock()
	p.gradingCached, p.gradingCachedAt = &enabled, p.now()
	p.gradingVersion++
	p.gradingMu.Unlock()
	return nil
}

// applyPushGrading decides whether one alert push may go out. With the switch off it allows everything and touches nothing.
func (p *Pusher) applyPushGrading(policy pushPolicy) (allow bool, reason string) {
	level := policy.level
	if level == "" {
		level = assistantwire.LevelP1
	}
	now := p.now()
	if !p.pushGradingOn() {
		return true, ""
	}
	key := strings.TrimSpace(policy.relatedKey)
	p.gradingMu.Lock()
	defer p.gradingMu.Unlock()
	if level == assistantwire.LevelP0 {
		// P0 is what the owner must do or decide themself: it always interrupts, before and whatever the 12-hour check
		// says, so no earlier push with the same key can swallow it. Its key then keeps lower levels quiet for the window.
		if key != "" {
			p.noteKeyPushedLocked(key, now)
		}
		return true, ""
	}
	if key != "" {
		if last, seen := p.gradingLastAlert[key]; seen && now.Sub(last) < gradingDedupWindow {
			return false, interceptReasonDedup
		}
	}
	if level == assistantwire.LevelP2 {
		return false, interceptReasonP2
	}
	return false, interceptReasonP1
}

// noteKeyPushedLocked remembers that key alerted at now, and forgets keys whose window is over. gradingMu is held.
func (p *Pusher) noteKeyPushedLocked(key string, now time.Time) {
	if p.gradingLastAlert == nil {
		p.gradingLastAlert = map[string]time.Time{}
	}
	for k, at := range p.gradingLastAlert {
		if now.Sub(at) >= gradingDedupWindow {
			delete(p.gradingLastAlert, k)
		}
	}
	p.gradingLastAlert[key] = now
}

// loadPushGradingState reads the switch once at startup; an absent or unreadable row is off.
func (p *Pusher) loadPushGradingState() {
	if p == nil || p.store == nil {
		return
	}
	if enabled, ok := p.readPushGrading(); ok {
		p.gradingMu.Lock()
		p.gradingCached, p.gradingCachedAt = &enabled, p.now()
		p.gradingMu.Unlock()
	}
}

// setPushGrading turns the switch on or off via persona_settings notifications.low_distraction. The managers are told
// at once, since they hold back their own cards by the switch too (Hello.QuietPush).
func (h *Hub) setPushGrading(ctx context.Context, on bool) error {
	if err := h.push.setPushGrading(ctx, on); err != nil {
		return err
	}
	h.broadcast(map[string]any{"type": "push_grading", "enabled": on})
	h.assistantUpdated()
	return nil
}
