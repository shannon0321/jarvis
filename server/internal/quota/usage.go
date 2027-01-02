package quota

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	quotaNameMost  = 80
	quotaShortMost = 40
	quotaLineMost  = 200
	quotaWinsMost  = 32
)

// ReportToUsageAccounts projects a gateway quota plugin's Report into sidebar UsageAccount rows so launchers served by
// GET /api/v1/launchers/{name}/quota appear automatically in GET /api/v1/usage/windows alongside local CLI accounts and
// configured account-pool gateways. Pure: no I/O, no credentials.
func ReportToUsageAccounts(launcher, displayName, agentType string, report Report, now time.Time) []proto.UsageAccount {
	launcher = strings.TrimSpace(launcher)
	if launcher == "" {
		return nil
	}
	gatewayName := clipText(plainText(cmp.Or(report.GatewayName, report.Gateway)), quotaNameMost)
	provider := cmp.Or(providerSlug(report.Gateway), providerSlug(launcher), providerSlug(agentType))
	if provider == "" {
		return nil
	}
	name := clipText(plainText(cmp.Or(displayName, gatewayName, launcher)), quotaNameMost)
	sampledAt := report.CheckedAt.UTC()
	if sampledAt.IsZero() || sampledAt.After(now) {
		sampledAt = now.UTC()
	}

	var windows []proto.UsageWindow
	multiPool := len(report.Pools) > 1 || (len(report.Pools) > 0 && len(report.Budget) > 0)
	var poolTrouble []string

	for _, w := range report.Budget {
		if len(windows) >= quotaWinsMost {
			break
		}
		if uw, ok := windowToUsage(w, "", "", now); ok {
			windows = append(windows, uw)
		}
	}

	for _, p := range report.Pools {
		poolName := clipText(plainText(p.Name), quotaShortMost)
		group := ""
		if multiPool {
			group = poolName
		}
		poolDetail := clipText(plainText(p.Detail), quotaLineMost)
		if isPoolTrouble(p.State) {
			msg := poolDetail
			if msg == "" {
				msg = p.State
			}
			if poolName != "" {
				poolTrouble = append(poolTrouble, poolName+": "+msg)
			} else if msg != "" {
				poolTrouble = append(poolTrouble, msg)
			}
		}
		for _, w := range p.Windows {
			if len(windows) >= quotaWinsMost {
				break
			}
			if uw, ok := windowToUsage(w, group, "", now); ok {
				if uw.Note == "" && poolDetail != "" && len(p.Windows) == 1 {
					uw.Note = poolDetail
				}
				windows = append(windows, uw)
			}
		}
		for _, mw := range p.Models {
			model := clipText(plainText(mw.Model), quotaShortMost)
			for _, w := range mw.Windows {
				if len(windows) >= quotaWinsMost {
					break
				}
				if uw, ok := windowToUsage(w, group, model, now); ok {
					windows = append(windows, uw)
				}
			}
		}
	}

	headline := clipText(plainText(report.Note), quotaLineMost)
	if headline == "" && len(poolTrouble) > 0 {
		headline = clipText(strings.Join(poolTrouble, " · "), quotaLineMost)
	}
	notice := ""
	if len(windows) == 0 {
		switch {
		case headline != "":
			notice = headline
			headline = ""
		case len(report.Usage) > 0:
			notice = clipText(formatUsageSummary(report.Usage[0]), quotaLineMost)
		default:
			for _, p := range report.Pools {
				if d := clipText(plainText(p.Detail), quotaLineMost); d != "" {
					notice = d
					break
				}
			}
		}
	}

	if len(windows) == 0 && notice == "" && headline == "" {
		return nil
	}

	sources := []string{}
	if gatewayName != "" {
		sources = append(sources, gatewayName)
	}
	plan := clipText(plainText(report.KeyName), quotaShortMost)

	acct := proto.UsageAccount{
		Provider:  provider,
		Name:      name,
		Plan:      plan,
		Headline:  headline,
		Notice:    notice,
		Windows:   windows,
		SampledAt: sampledAt,
		Sources:   sources,
		Launchers: []string{launcher},
		Pass:      true,
		Origin:    "launcher-quota:" + launcher,
	}
	if acct.Windows == nil {
		acct.Windows = []proto.UsageWindow{}
	}
	return []proto.UsageAccount{acct}
}

func windowToUsage(w Window, group, model string, now time.Time) (proto.UsageWindow, bool) {
	if w.ResetsAt != nil && !w.ResetsAt.After(now) {
		return proto.UsageWindow{}, false
	}
	used, ok := windowUsedPercent(w)
	if !ok {
		return proto.UsageWindow{}, false
	}
	rawLabel := clipText(plainText(w.Label), quotaShortMost)
	minutes := inferWindowMinutes(rawLabel)
	label := rawLabel
	title := ""
	if minutes > 0 {
		label = proto.WindowLabel(minutes)
		if rawLabel != "" && !strings.EqualFold(rawLabel, label) {
			title = rawLabel
		}
	}
	var resetsAt *time.Time
	if w.ResetsAt != nil {
		t := w.ResetsAt.UTC()
		resetsAt = &t
	}
	return proto.UsageWindow{
		Label:         label,
		WindowMinutes: minutes,
		UsedPercent:   used,
		ResetsAt:      resetsAt,
		Model:         model,
		Group:         group,
		Title:         title,
		Note:          clipText(formatWindowNote(w), quotaLineMost),
	}, true
}

func windowUsedPercent(w Window) (float64, bool) {
	if w.UsedRatio != nil && !math.IsNaN(*w.UsedRatio) && !math.IsInf(*w.UsedRatio, 0) {
		p := math.Min(100, math.Max(0, *w.UsedRatio*100))
		return math.Round(p*1e9) / 1e9, true
	}
	if w.Used != nil && w.Limit != nil && !math.IsNaN(*w.Used) && !math.IsInf(*w.Used, 0) &&
		!math.IsNaN(*w.Limit) && !math.IsInf(*w.Limit, 0) && *w.Used >= 0 && *w.Limit > 0 {
		p := math.Min(100, math.Max(0, (*w.Used / *w.Limit)*100))
		return math.Round(p*1e9) / 1e9, true
	}
	if w.Exhausted {
		return 100, true
	}
	return 0, false
}

// inferWindowMinutes extracts standard window lengths from English and Chinese quota window labels.
func inferWindowMinutes(label string) int {
	s := strings.ToLower(strings.TrimSpace(label))
	if s == "" {
		return 0
	}
	// Exact shorthand like "5h", "7d", "1w", "30d", "45m".
	if n, ok := parseCompactSpan(s); ok {
		return n
	}
	// Check individual tokens in mixed labels like "5h window" or "7d budget".
	for _, tok := range strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || r == '_' || r == '-' || r == '/' || r == ':' || r == '(' || r == ')' || r == '（' || r == '）' // i18n-ignore: parses upstream Chinese quota window labels
	}) {
		if n, ok := parseCompactSpan(tok); ok {
			return n
		}
	}
	switch {
	case strings.Contains(s, "five hour"), strings.Contains(s, "five_hour"), strings.Contains(s, "fivehour"),
		strings.Contains(s, "5 hour"), strings.Contains(s, "5小时"), strings.Contains(s, "5 小时"): // i18n-ignore: parses upstream Chinese quota window labels
		return 300
	case strings.Contains(s, "weekly"), strings.Contains(s, "week"), strings.Contains(s, "7 day"),
		strings.Contains(s, "7天"), strings.Contains(s, "7 天"), strings.Contains(s, "周"), strings.Contains(s, "週"): // i18n-ignore: parses upstream Chinese quota window labels
		return 10080
	case strings.Contains(s, "monthly"), strings.Contains(s, "month"), strings.Contains(s, "30 day"),
		strings.Contains(s, "30天"), strings.Contains(s, "月"): // i18n-ignore: parses upstream Chinese quota window labels
		return 43200
	case strings.Contains(s, "daily"), strings.Contains(s, "today"), strings.Contains(s, "day"),
		strings.Contains(s, "今日"), strings.Contains(s, "每日"), strings.Contains(s, "当日"), strings.Contains(s, "天"), strings.Contains(s, "日"): // i18n-ignore: parses upstream Chinese quota window labels
		return 1440
	case strings.Contains(s, "hourly"), strings.Contains(s, "hour"), strings.Contains(s, "小时"): // i18n-ignore: parses upstream Chinese quota window labels
		return 60
	}
	return 0
}

func parseCompactSpan(tok string) (int, bool) {
	if len(tok) < 2 {
		return 0, false
	}
	unit := tok[len(tok)-1]
	mult := 0
	switch unit {
	case 'm':
		mult = 1
	case 'h':
		mult = 60
	case 'd':
		mult = 1440
	case 'w':
		mult = 10080
	default:
		return 0, false
	}
	n, err := strconv.Atoi(tok[:len(tok)-1])
	if err != nil || n <= 0 || n > 366*1440/mult {
		return 0, false
	}
	return n * mult, true
}

func isPoolTrouble(state string) bool {
	s := strings.ToLower(strings.TrimSpace(state))
	if s == "" {
		return false
	}
	return !slices.Contains([]string{"available", "ok", "unsupported"}, s)
}

func formatWindowNote(w Window) string {
	if w.Used == nil || w.Limit == nil || math.IsNaN(*w.Used) || math.IsNaN(*w.Limit) || math.IsInf(*w.Used, 0) || math.IsInf(*w.Limit, 0) {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(w.Unit)) {
	case "usd":
		return fmt.Sprintf("$%s / $%s", formatMoney(*w.Used), formatMoney(*w.Limit))
	case "tokens":
		return fmt.Sprintf("%s / %s tokens", formatCompact(*w.Used), formatCompact(*w.Limit))
	case "requests":
		return fmt.Sprintf("%s / %s req", formatCompact(*w.Used), formatCompact(*w.Limit))
	case "credits":
		return fmt.Sprintf("%s / %s", formatCompact(*w.Used), formatCompact(*w.Limit))
	default:
		return ""
	}
}

func formatUsageSummary(u Usage) string {
	parts := []string{}
	if label := plainText(u.Label); label != "" {
		parts = append(parts, label)
	}
	if u.Requests > 0 || u.Tokens > 0 {
		parts = append(parts, fmt.Sprintf("%s req · %s tokens", formatCompact(float64(u.Requests)), formatCompact(float64(u.Tokens))))
	}
	if u.CostUSD != nil && !math.IsNaN(*u.CostUSD) && !math.IsInf(*u.CostUSD, 0) {
		parts = append(parts, "$"+formatMoney(*u.CostUSD))
	}
	return strings.Join(parts, " · ")
}

func formatMoney(v float64) string {
	if math.Abs(v) >= 100 {
		return strconv.FormatFloat(v, 'f', 0, 64)
	}
	return strconv.FormatFloat(v, 'f', 2, 64)
}

func formatCompact(v float64) string {
	abs := math.Abs(v)
	trim := func(n float64, suffix string) string {
		s := strconv.FormatFloat(n, 'f', 1, 64)
		return strings.TrimSuffix(s, ".0") + suffix
	}
	switch {
	case abs >= 1e9:
		return trim(v/1e9, "B")
	case abs >= 1e6:
		return trim(v/1e6, "M")
	case abs >= 1e4:
		return trim(v/1e3, "K")
	default:
		return strconv.FormatFloat(v, 'f', 0, 64)
	}
}

func providerSlug(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	if raw == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		case r == '.' || r == '/' || unicode.IsSpace(r):
			if b.Len() > 0 && b.String()[b.Len()-1] != '-' {
				b.WriteByte('-')
			}
		}
		if b.Len() >= 32 {
			break
		}
	}
	out := strings.Trim(b.String(), "-_")
	if out == "" || !((out[0] >= 'a' && out[0] <= 'z') || (out[0] >= '0' && out[0] <= '9')) {
		return ""
	}
	return out
}

func plainText(s string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)), " ")
}

func clipText(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}
