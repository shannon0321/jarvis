package usagewindows

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// Merge keeps the newest sample for each source until it ages out.
func Merge(kept, found map[string]proto.UsageNodeAccount, now time.Time, maxAge time.Duration) map[string]proto.UsageNodeAccount {
	out := map[string]proto.UsageNodeAccount{}
	for k, a := range kept {
		if now.Sub(a.SampledAt) <= maxAge {
			out[k] = a
		}
	}
	for k, a := range found {
		previous := out[k]
		if a.SampledAt.Before(previous.SampledAt) ||
			(a.SampledAt.Equal(previous.SampledAt) && previous.AccountKey != "" && a.AccountKey == "") {
			continue
		}
		out[k] = a
	}
	return out
}

// Carry is a partial report's windows with those of previous, its source's last sample, that it does not mention: what
// it leaves out is unknown, not gone. Each says when it was measured, and goes when it resets or is older than maxAge.
// Nothing is carried when a plan window of both resets at another time: the source is another account's now.
func Carry(report, previous proto.UsageAccount, now time.Time, maxAge time.Duration) []proto.UsageWindow {
	out := slices.Clone(report.Windows)
	for _, w := range LiveWindows(previous.Windows, now) {
		if w.SampledAt == nil {
			w.SampledAt = &previous.SampledAt
		}
		i := slices.IndexFunc(report.Windows, func(v proto.UsageWindow) bool {
			// An event names a model's family ("Opus"), /usage its version ("Opus 5.5"): one allowance.
			return v.WindowMinutes == w.WindowMinutes && (v.Model == w.Model || v.Model != "" && strings.HasPrefix(w.Model, v.Model+" "))
		})
		if i < 0 {
			if now.Sub(*w.SampledAt) <= maxAge {
				out = append(out, w)
			}
			continue
		}
		if a, b := report.Windows[i].ResetsAt, w.ResetsAt; w.Model == "" && a != nil && b != nil && !a.Round(time.Second).Equal(b.Round(time.Second)) {
			return report.Windows
		}
	}
	return LiveWindows(out, now)
}

// LiveWindows drops windows that have already reset and orders the rest shortest first.
func LiveWindows(in []proto.UsageWindow, now time.Time) []proto.UsageWindow {
	var out []proto.UsageWindow
	for _, w := range in {
		if w.ResetsAt != nil && !w.ResetsAt.After(now) {
			continue
		}
		out = append(out, w)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].WindowMinutes < out[j].WindowMinutes })
	return out
}

// ClampPercent bounds a percentage to [0, 100], turning NaN and negatives into 0.
func ClampPercent(p float64) float64 {
	if math.IsNaN(p) || p < 0 {
		return 0
	}
	return math.Min(p, 100)
}

// SourceDigest hashes a physical source identifier into a stable hex key.
func SourceDigest(value string) string {
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}

// CodexAccountName formats a Codex plan name for display.
func CodexAccountName(plan string) string {
	if plan == "" {
		return "Codex"
	}
	return "Codex " + strings.ToUpper(plan[:1]) + plan[1:]
}

// ParseClaudeStatusLimits reads a local status-line drop or the subscription
// part of a /usage response. Separate drops can name their launchers.
func ParseClaudeStatusLimits(data []byte, mod, now time.Time) (proto.UsageAccount, bool) {
	var in struct {
		Launcher   string                     `json:"launcher"`
		RateLimits map[string]json.RawMessage `json:"rate_limits"`
		Report     json.RawMessage            `json:"usage_report"`
	}
	if json.Unmarshal(data, &in) != nil {
		return proto.UsageAccount{}, false
	}
	a := proto.UsageAccount{Provider: "claude", Name: "Claude", SampledAt: mod.UTC()}
	if in.Launcher != "" {
		if !validLauncherName(in.Launcher) || strings.ContainsAny(in.Launcher, `/\`) {
			return proto.UsageAccount{}, false
		}
		a.Launchers = []string{in.Launcher}
	}
	if in.Report != nil {
		a.Windows = transcript.ClaudeReportWindows(in.Report, now)
	} else {
		for _, key := range transcript.ClaudeQuotaKeys() {
			var w struct {
				UsedPercentage *float64        `json:"used_percentage"`
				ResetsAt       json.RawMessage `json:"resets_at"`
			}
			if raw, ok := in.RateLimits[key]; ok && json.Unmarshal(raw, &w) == nil && w.UsedPercentage != nil {
				a.Windows = append(a.Windows, transcript.ClaudeQuotaWindow(key, *w.UsedPercentage, w.ResetsAt))
			}
		}
		a.Windows = LiveWindows(a.Windows, now)
	}
	return a, len(a.Windows) != 0
}
