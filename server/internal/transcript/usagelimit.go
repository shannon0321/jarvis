package transcript

import (
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

// Subscription usage limits in Claude Code's words. Its own record
// says more (the assistant line's quotaLimits, read by the parser); these read the words for what an older version
// wrote, a launcher check's output and a node that does not send the record's fields yet.

// UsageLimitText: text is Claude Code's line for a subscription usage limit (only as the start of the text: a reply
// may quote one). The pattern lives in assistantwire, which CutOff shares; a contract package cannot import this one.
func UsageLimitText(text string) bool {
	return turnmodel.UsageLimitText(text)
}

// usageLimitReset is how Claude Code says when a limit resets: "resets 4:20pm (Area/City)", "resets at 4pm (UTC)"; past
// a day "resets Sep 28, 4pm (…)" ("Sep 28 at 4pm" in some locales' data), another year "resets Jan 2, 2027, 4pm (…)".
// The time zone is the one Claude Code's machine runs in, as an IANA name.
var usageLimitReset = lazyre.New(`(?i)\bresets (?:at )?(?:(jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)[a-z]* (\d{1,2})(?:, (\d{4}))?(?:,| at) )?` +
	`(\d{1,2})(?::(\d{2}))?\s?([ap]m) \(([A-Za-z]+(?:/[A-Za-z0-9_+\-]+)*)\)`)

// usageLimitResetIn is how Antigravity says it: "Resets in 8m34s", from when the text was written.
var usageLimitResetIn = lazyre.New(`(?i)\bresets in (\d[\dhms]*)`)

// fiveHourLimit is how Claude Code names its 5-hour window on the line before the reset ("You've hit your 5-hour
// limit", "session limit" in older versions). The weekly, Opus and Sonnet limits have their own names.
var fiveHourLimit = lazyre.New(`(?i)\b(?:5-hour|session) limit\b`)

// fiveHourWindow: a 5-hour limit resets at most this long after its line was written.
const fiveHourWindow = 5 * time.Hour

var months = map[string]time.Month{"jan": time.January, "feb": time.February, "mar": time.March, "apr": time.April,
	"may": time.May, "jun": time.June, "jul": time.July, "aug": time.August, "sep": time.September, "oct": time.October,
	"nov": time.November, "dec": time.December}

// UsageLimitReset is when the limit text speaks of resets, read off its words (usageLimitReset, usageLimitResetIn), as
// the first such moment after at (when the text was written). A clock time without a time zone is not read: it is the
// local time of a machine the reader may not be on. False when the words name no time this can place.
//
// Claude Code writes the time alone when the reset is at most 24 hours off, whichever limit it is, and the date with it
// further off. A time alone that is not after at is tomorrow's, except on a 5-hour limit's line: it resets within
// fiveHourWindow, so when tomorrow's is further off the time is the reset that has just passed (the line was read a
// little after it, #9386), returned as it is: past, the limit is over.
func UsageLimitReset(text string, at time.Time) (time.Time, bool) {
	if turnmodel.GatewayQuotaText(text) {
		return GatewayAvailableAgain(text, at)
	}
	if quota403Error(text, 0) {
		return quota403Reset(text, at)
	}
	return parseUsageLimitReset(text, at)
}

func parseUsageLimitReset(text string, at time.Time) (time.Time, bool) {
	if m := usageLimitResetIn.FindStringSubmatch(text); m != nil && !at.IsZero() {
		if in, err := time.ParseDuration(strings.ToLower(m[1])); err == nil {
			return at.Add(in).UTC(), true
		}
	}
	m := usageLimitReset.FindStringSubmatch(text)
	if m == nil || at.IsZero() {
		return time.Time{}, false
	}
	loc, ok := zone(m[7])
	if !ok {
		return time.Time{}, false
	}
	hour, _ := strconv.Atoi(m[4])
	minute, _ := strconv.Atoi(m[5]) // none: 0
	if hour < 1 || hour > 12 || minute > 59 {
		return time.Time{}, false
	}
	hour %= 12
	if strings.EqualFold(m[6], "pm") {
		hour += 12
	}
	now := at.In(loc)
	if m[1] == "" { // a time of day: today's, else tomorrow's (a 5-hour limit's: the one just past, see above)
		t := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, loc)
		if !t.After(now.Add(-time.Minute)) {
			next := time.Date(now.Year(), now.Month(), now.Day()+1, hour, minute, 0, 0, loc)
			if !next.After(now.Add(fiveHourWindow)) || !namesFiveHourLimit(text, m[0]) {
				t = next
			}
		}
		return t.UTC(), true
	}
	day, _ := strconv.Atoi(m[2])
	month := months[strings.ToLower(m[1])]
	if day < 1 || day > 31 {
		return time.Time{}, false
	}
	year := now.Year()
	if m[3] != "" {
		year, _ = strconv.Atoi(m[3])
	}
	t := time.Date(year, month, day, hour, minute, 0, 0, loc)
	if t.Day() != day {
		return time.Time{}, false // Feb 30
	}
	if m[3] == "" && t.Before(now.Add(-time.Hour)) {
		t = time.Date(year+1, month, day, hour, minute, 0, 0, loc) // "Jan 2" written on Dec 30
	}
	return t.UTC(), true
}

var gatewayAvailable = lazyre.New(`(?i)available again at (?:(\d{4}-\d{2}-\d{2})\s+)?(\d{2}:\d{2})\s*UTC\b`)

// GatewayAvailableAgain reads the UTC reset given by a gateway. Undated clocks are anchored to the error's
// timestamp, never the time a stopped session happens to be listed after its reset.
func GatewayAvailableAgain(text string, at time.Time) (time.Time, bool) {
	m := gatewayAvailable.FindStringSubmatch(text)
	if m == nil {
		return time.Time{}, false
	}
	date := m[1]
	if date == "" {
		if at.IsZero() {
			return time.Time{}, false
		}
		date = at.UTC().Format("2006-01-02")
	}
	t, err := time.Parse("2006-01-02 15:04", date+" "+m[2])
	if err != nil {
		return time.Time{}, false
	}
	if m[1] == "" && !t.After(at) {
		t = t.Add(24 * time.Hour)
	}
	return t, true
}

// GatewayErrorKind classifies known gateway quota and capacity shapes, including gateways that report quota exhaustion
// with HTTP 403. Other rate limits keep their existing policy.
func GatewayErrorKind(text string, at time.Time) (string, time.Time) {
	if turnmodel.GatewayQuotaText(text) {
		reset, _ := GatewayAvailableAgain(text, at)
		return proto.TurnErrorUsageLimit, reset
	}
	if kind, reset := quota403Kind(text, 0, at); kind != "" {
		return kind, reset
	}
	if turnmodel.GatewayCapacityText(text) {
		return proto.TurnErrorTransient, time.Time{}
	}
	return "", time.Time{}
}

var (
	status403Error    = lazyre.New(`(?i)(?:^|\b(?:http(?:/\d(?:\.\d)?)?|api\s+error|request\s+rejected|status(?:\s+code)?|error)\b[^\n\d]{0,12})\(?403\)?\b`)
	quota403Timestamp = lazyre.New(`(?i)(\d{4}-\d{2}-\d{2})[T ](\d{2}:\d{2}(?::\d{2})?)(?:\.\d+)?(?:\s*(Z|[+-]\d{2}:?\d{2}|UTC|GMT|\([A-Za-z]+(?:/[A-Za-z0-9_+\-]+)*\)))?`)
)

// quota403Kind classifies HTTP 403 responses whose error body reports a quota or usage limit rather than an
// authentication, key, billing or region refusal.
func quota403Kind(text string, apiStatus int, at time.Time) (string, time.Time) {
	if !quota403Error(text, apiStatus) {
		return "", time.Time{}
	}
	reset, _ := quota403Reset(text, at)
	return proto.TurnErrorUsageLimit, reset
}

func quota403Error(text string, apiStatus int) bool {
	if apiStatus != 0 && apiStatus != 403 {
		return false
	}
	if apiStatus != 403 && !status403Error.MatchString(text) {
		return false
	}
	return hasQuota403Words(text)
}

func hasQuota403Words(text string) bool {
	lower := strings.ToLower(text)
	for _, w := range []string{"quota", "usage limit", "usage_limit", "rate limit", "rate_limit"} {
		if strings.Contains(lower, w) {
			return true
		}
	}
	// i18n-ignore: matches upstream gateway quota error text
	for _, w := range []string{"额度已经用完", "额度已用完", "额度用完", "额度已耗尽", "额度耗尽", "额度不足", "额度上限", "达到额度", "超出额度", "超过额度", "限额"} {
		if strings.Contains(text, w) {
			return true
		}
	}
	// i18n-ignore: matches upstream gateway quota error text
	return strings.Contains(text, "额度") && (strings.Contains(text, "恢复") || strings.Contains(text, "用完") || strings.Contains(text, "耗尽"))
}

func quota403Reset(text string, at time.Time) (time.Time, bool) {
	if t, ok := GatewayAvailableAgain(text, at); ok {
		return t, true
	}
	if t, ok := parseUsageLimitReset(text, at); ok {
		return t, true
	}
	m := quota403Timestamp.FindStringSubmatch(text)
	if m == nil {
		return time.Time{}, false
	}
	stamp := m[1] + " " + m[2]
	layout := "2006-01-02 15:04"
	if len(m[2]) == 8 {
		layout = "2006-01-02 15:04:05"
	}
	tz := strings.TrimSpace(m[3])
	switch {
	case tz == "":
		loc := time.UTC
		if hasChineseResetCue(text) {
			loc = chinaZone()
		}
		t, err := time.ParseInLocation(layout, stamp, loc)
		if err != nil {
			return time.Time{}, false
		}
		return t.UTC(), true
	case strings.EqualFold(tz, "Z"), strings.EqualFold(tz, "UTC"), strings.EqualFold(tz, "GMT"):
		t, err := time.ParseInLocation(layout, stamp, time.UTC)
		if err != nil {
			return time.Time{}, false
		}
		return t.UTC(), true
	case strings.HasPrefix(tz, "(") && strings.HasSuffix(tz, ")"):
		loc, ok := zone(tz[1 : len(tz)-1])
		if !ok {
			return time.Time{}, false
		}
		t, err := time.ParseInLocation(layout, stamp, loc)
		if err != nil {
			return time.Time{}, false
		}
		return t.UTC(), true
	default:
		offsetLayout := "-07:00"
		if !strings.Contains(tz, ":") {
			offsetLayout = "-0700"
		}
		t, err := time.Parse(layout+" "+offsetLayout, stamp+" "+tz)
		if err != nil {
			return time.Time{}, false
		}
		return t.UTC(), true
	}
}

func hasChineseResetCue(text string) bool {
	// i18n-ignore: matches upstream Chinese gateway quota reset wording
	return strings.Contains(text, "额度") || strings.Contains(text, "限额") || strings.Contains(text, "恢复")
}

func chinaZone() *time.Location {
	if loc, ok := zone("Asia/Shanghai"); ok {
		return loc
	}
	return time.FixedZone("UTC+8", 8*3600)
}

// namesFiveHourLimit: the line of text that holds the reset words match names the 5-hour limit before them.
func namesFiveHourLimit(text, match string) bool {
	before := text[:strings.Index(text, match)] // the leftmost match is the words' first occurrence
	if i := strings.LastIndexByte(before, '\n'); i >= 0 {
		before = before[i+1:]
	}
	return fiveHourLimit.MatchString(before)
}

// zones keeps the time zones UsageLimitReset loaded (name → *time.Location): the session lists read the same limit's
// words each time they are built, and time.LoadLocation reads the zone file every call. Only real zones are kept,
// so the words cannot grow it past the zone database.
var zones sync.Map

func zone(name string) (*time.Location, bool) {
	if name == "Local" {
		return nil, false // the reader's own zone, not the writer's
	}
	if v, ok := zones.Load(name); ok {
		return v.(*time.Location), true
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, false
	}
	zones.Store(name, loc)
	return loc, true
}
