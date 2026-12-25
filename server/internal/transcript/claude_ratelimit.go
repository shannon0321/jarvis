package transcript

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ClaudeQuotaKeys lists the plan and model meters carried in Claude Code's rate-limit events.
// Spend and overage meters do not measure the subscription allowance.
func ClaudeQuotaKeys() []string {
	return []string{"five_hour", "seven_day", "seven_day_opus", "seven_day_sonnet"}
}

type claudeMeter struct {
	Utilization *float64        `json:"utilization"`
	ResetsAt    json.RawMessage `json:"resetsAt"`
}

// ClaudeQuotaWindow maps an explicit meter to its scope. The model of a conversation
// does not turn a plan-wide limit into a model limit.
func ClaudeQuotaWindow(key string, used float64, reset json.RawMessage) proto.UsageWindow {
	minutes, model := 7*24*60, ""
	if key == "five_hour" {
		minutes = 5 * 60
	} else if suffix, ok := strings.CutPrefix(key, "seven_day_"); ok && suffix != "" {
		model = strings.ToUpper(suffix[:1]) + suffix[1:]
	}
	w := proto.UsageWindow{Label: proto.WindowLabel(minutes), WindowMinutes: minutes, Model: model, UsedPercent: math.Min(math.Max(used, 0), 100)}
	if t, ok := ParseResetsAt(reset); ok {
		w.ResetsAt = &t
	}
	return w
}

// ClaudeRateLimitAccount reads a live stream-json quota event, including a single
// active meter when the CLI omits unifiedWindows, or an explicit /usage response.
func ClaudeRateLimitAccount(line []byte, now time.Time) (proto.UsageAccount, bool) {
	var ev struct {
		Type   string          `json:"type"`
		Replay bool            `json:"isReplay"`
		Report json.RawMessage `json:"usage_report"`
		Info   struct {
			claudeMeter
			Type    string                 `json:"rateLimitType"`
			Windows map[string]claudeMeter `json:"unifiedWindows"`
		} `json:"rate_limit_info"`
	}
	if json.Unmarshal(line, &ev) != nil || ev.Replay {
		return proto.UsageAccount{}, false
	}
	a := proto.UsageAccount{Provider: "claude", Name: "Claude", SampledAt: now.UTC()}
	switch ev.Type {
	case "assistant":
		a.Windows = ClaudeReportWindows(ev.Report, now)
	case "rate_limit_event":
		a.Partial = true // the CLI sends the meters of this request, not every one the account has
		for _, key := range ClaudeQuotaKeys() {
			m := ev.Info.Windows[key]
			if m.Utilization == nil && ev.Info.Type == key {
				m = ev.Info.claudeMeter
			}
			if m.Utilization == nil {
				continue
			}
			// Event utilization is a fraction. Round so 0.29 reads as 29.
			w := ClaudeQuotaWindow(key, math.Round(*m.Utilization*100*1e9)/1e9, m.ResetsAt)
			if w.ResetsAt == nil || w.ResetsAt.After(now) {
				a.Windows = append(a.Windows, w)
			}
		}
	}
	return a, len(a.Windows) != 0
}

// ClaudeReportWindows reads only the subscription rows of a structured /usage report.
// Unlike event utilization, percent is already on a 0–100 scale.
func ClaudeReportWindows(data json.RawMessage, now time.Time) []proto.UsageWindow {
	var report struct {
		RateLimits struct {
			Limits []struct {
				Kind     string          `json:"kind"`
				Percent  *float64        `json:"percent"`
				ResetsAt json.RawMessage `json:"resets_at"`
				Scope    struct {
					Model struct {
						DisplayName string `json:"display_name"`
					} `json:"model"`
				} `json:"scope"`
			} `json:"limits"`
		} `json:"rate_limits"`
	}
	if json.Unmarshal(data, &report) != nil {
		return nil
	}
	var wins []proto.UsageWindow
	for _, row := range report.RateLimits.Limits {
		if row.Percent == nil {
			continue
		}
		key, model := "seven_day", ""
		switch row.Kind {
		case "session":
			key = "five_hour"
		case "weekly_all":
		case "weekly_scoped":
			model = strings.TrimSpace(row.Scope.Model.DisplayName)
			if model == "" || len(model) > 256 || strings.ContainsFunc(model, unicode.IsControl) {
				continue
			}
		default:
			continue
		}
		w := ClaudeQuotaWindow(key, *row.Percent, row.ResetsAt)
		w.Model = model
		if w.ResetsAt != nil {
			// Match the event's reset second when /usage includes fractional seconds.
			reset := w.ResetsAt.Round(time.Second)
			if !reset.After(now) {
				continue
			}
			w.ResetsAt = &reset
		}
		if slices.ContainsFunc(wins, func(v proto.UsageWindow) bool {
			return v.WindowMinutes == w.WindowMinutes && v.Model == w.Model
		}) {
			continue
		}
		wins = append(wins, w)
		if len(wins) == 32 {
			break
		}
	}
	slices.SortStableFunc(wins, func(a, b proto.UsageWindow) int { return a.WindowMinutes - b.WindowMinutes })
	return wins
}
