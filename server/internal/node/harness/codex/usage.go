package codex

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/pathutil"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

type rateLimitWindowPayload struct {
	UsedPercent        *float64        `json:"usedPercent"`
	UsedPercentSnake   *float64        `json:"used_percent"`
	WindowMins         *int            `json:"windowDurationMins"`
	WindowMinutes      *int            `json:"windowMinutes"`
	WindowMinutesSnake *int            `json:"window_minutes"`
	ResetsAt           json.RawMessage `json:"resetsAt"`
	ResetsAtSnake      json.RawMessage `json:"resets_at"`
}

func (w *rateLimitWindowPayload) usageWindow(now time.Time) (proto.UsageWindow, bool) {
	if w == nil {
		return proto.UsageWindow{}, false
	}
	usedPtr := w.UsedPercent
	if usedPtr == nil {
		usedPtr = w.UsedPercentSnake
	}
	minsPtr := w.WindowMins
	if minsPtr == nil {
		minsPtr = w.WindowMinutes
	}
	if minsPtr == nil {
		minsPtr = w.WindowMinutesSnake
	}
	if usedPtr == nil || minsPtr == nil || *minsPtr <= 0 || math.IsNaN(*usedPtr) || math.IsInf(*usedPtr, 0) {
		return proto.UsageWindow{}, false
	}
	used := math.Min(100, math.Max(0, *usedPtr))
	uw := proto.UsageWindow{
		Label:         proto.WindowLabel(*minsPtr),
		WindowMinutes: *minsPtr,
		UsedPercent:   used,
	}
	rawReset := w.ResetsAt
	if len(rawReset) == 0 {
		rawReset = w.ResetsAtSnake
	}
	if t, ok := transcript.ParseResetsAt(rawReset); ok {
		if !t.After(now) {
			return proto.UsageWindow{}, false
		}
		utc := t.UTC()
		uw.ResetsAt = &utc
	}
	return uw, true
}

// ParseRateLimitsNotification decodes a Codex app-server `account/rateLimits/updated` notification into a
// proto.UsageAccount. Returns ok=false for empty payloads or non-Codex model-only limit buckets.
func ParseRateLimitsNotification(params json.RawMessage, launcher string, now time.Time) (proto.UsageAccount, bool) {
	type rateLimitBlock struct {
		LimitID       string                  `json:"limitId"`
		LimitIDSnake  string                  `json:"limit_id"`
		PlanType      string                  `json:"planType"`
		PlanTypeSnake string                  `json:"plan_type"`
		Primary       *rateLimitWindowPayload `json:"primary"`
		Secondary     *rateLimitWindowPayload `json:"secondary"`
	}
	var payload struct {
		RateLimits      *rateLimitBlock `json:"rateLimits"`
		RateLimitsSnake *rateLimitBlock `json:"rate_limits"`
	}
	if len(params) == 0 || json.Unmarshal(params, &payload) != nil {
		return proto.UsageAccount{}, false
	}
	rl := payload.RateLimits
	if rl == nil {
		rl = payload.RateLimitsSnake
	}
	if rl == nil {
		return proto.UsageAccount{}, false
	}
	limitID := strings.ToLower(strings.TrimSpace(cmp.Or(rl.LimitID, rl.LimitIDSnake)))
	if limitID != "" && limitID != "codex" {
		return proto.UsageAccount{}, false
	}
	var windows []proto.UsageWindow
	for _, w := range []*rateLimitWindowPayload{rl.Primary, rl.Secondary} {
		if uw, ok := w.usageWindow(now); ok {
			windows = append(windows, uw)
		}
	}
	if len(windows) == 0 {
		return proto.UsageAccount{}, false
	}
	sort.SliceStable(windows, func(i, j int) bool { return windows[i].WindowMinutes < windows[j].WindowMinutes })
	plan := strings.ToLower(strings.TrimSpace(cmp.Or(rl.PlanType, rl.PlanTypeSnake)))
	name := "Codex"
	if plan != "" {
		name = "Codex " + strings.ToUpper(plan[:1]) + plan[1:]
	}
	acct := proto.UsageAccount{
		Provider:  "codex",
		Name:      name,
		Plan:      plan,
		Windows:   windows,
		SampledAt: now.UTC(),
	}
	if l := strings.TrimSpace(launcher); l != "" && l != "." && l != "/" {
		acct.Launchers = []string{l}
	}
	return acct, true
}

func (p *companion) reportRateLimits(params json.RawMessage) {
	r := p.r
	r.mu.Lock()
	launcher := ""
	if p.primary != nil {
		launcher = p.primary.row.Launcher
	}
	r.mu.Unlock()
	acct, ok := ParseRateLimitsNotification(params, launcher, r.cfg.Clock.Now())
	if !ok {
		return
	}
	peer := r.peer.Load()
	if peer == nil {
		return
	}
	// When running the default Codex home profile, attach the matching bare home digest as SourceKey (matching
	// collectUsageWindows) so live app-server rate-limit updates unify with local rollout files and preserve the exact
	// sidebar UsageAccount.ID across rollouts and live notifications.
	if p.catalogHome != "" {
		sum := sha256.Sum256([]byte(pathutil.Real(p.catalogHome)))
		_ = peer.Notify("usage.windows", proto.UsageNodeAccount{
			UsageAccount: acct,
			SourceKey:    hex.EncodeToString(sum[:]),
		})
		return
	}
	_ = peer.Notify("usage.windows", acct)
}
