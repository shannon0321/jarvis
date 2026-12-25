// Package schedcron parses, validates, advances, and describes 5-field Vixie cron
// expressions for Persona scheduled tasks in the owner's time zone.
package schedcron

import (
	"strconv"
	"strings"
	"sync"
	"time"

	crondesc "github.com/lnquy/cron"
	"github.com/robfig/cron/v3"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// MinEvery is the minimum minutes between consecutive scheduled runs.
const MinEvery = 5

// Runs is how many upcoming runs a view, preview, and tool reply list.
const Runs = 5

// cronStar is robfig's mark of a field written as * (its starBit): a day field with it leaves the other one in charge.
const cronStar = 1 << 63

var cronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

var cronAliases = map[string]string{
	"@yearly":   "0 0 1 1 *",
	"@annually": "0 0 1 1 *",
	"@monthly":  "0 0 1 * *",
	"@weekly":   "0 0 * * 0",
	"@daily":    "0 0 * * *",
	"@midnight": "0 0 * * *",
	"@hourly":   "0 * * * *",
}

// cronFields name the five fields in errors, with what each takes.
var cronFields = [5]string{
	"assistant-schedule.cron_minute",
	"assistant-schedule.cron_hour",
	"assistant-schedule.cron_day_of_month",
	"assistant-schedule.cron_month",
	"assistant-schedule.cron_day_of_week",
}

// Rule is a parsed 5-field cron expression matched on the wall clock.
type Rule struct {
	Expr   string             // as stored: trimmed, single spaces, an alias as written
	Fields [5]string          // the five fields it stands for, aliases spelled out and 7 read as Sunday
	Spec   *cron.SpecSchedule // matched on the wall clock, written in UTC
}

// Parse reads a cron expression; errors say what is wrong in English for tools and localized for users.
func Parse(expr string) (Rule, error) {
	expr = strings.Join(strings.Fields(expr), " ")
	q := strconv.Quote(expr)
	if expr == "" {
		return Rule{}, i18n.ErrEnglish("assistant-schedule.cron_empty")
	}
	if upper := strings.ToUpper(expr); strings.HasPrefix(upper, "TZ=") || strings.HasPrefix(upper, "CRON_TZ=") {
		return Rule{}, i18n.ErrEnglish("assistant-schedule.cron_zone", i18n.Args{"cron": q})
	}
	written := strings.Fields(expr)
	if strings.HasPrefix(expr, "@") {
		if strings.EqualFold(written[0], "@every") {
			return Rule{}, i18n.ErrEnglish("assistant-schedule.cron_every", i18n.Args{"min": MinEvery})
		}
		alias, ok := cronAliases[strings.ToLower(written[0])]
		if !ok || len(written) > 1 {
			return Rule{}, i18n.ErrEnglish("assistant-schedule.cron_alias", i18n.Args{"cron": q})
		}
		written = strings.Fields(alias)
	}
	if len(written) != 5 {
		return Rule{}, i18n.ErrEnglish("assistant-schedule.cron_fields", i18n.Args{"cron": q, "n": len(written)})
	}
	r := Rule{Expr: expr}
	copy(r.Fields[:], written)
	r.Fields[4] = sundaySeven(r.Fields[4])
	sched, err := cronParser.Parse(strings.Join(r.Fields[:], " "))
	if err != nil {
		return Rule{}, cronFieldError(q, written, r.Fields)
	}
	spec, ok := sched.(*cron.SpecSchedule)
	if !ok {
		return Rule{}, i18n.ErrEnglish("assistant-schedule.cron_alias", i18n.Args{"cron": q})
	}
	spec.Location = time.UTC
	if strings.HasPrefix(r.Fields[2], "*") {
		spec.Dom |= cronStar
	}
	if strings.HasPrefix(r.Fields[4], "*") {
		spec.Dow |= cronStar
	}
	r.Spec = spec
	if g := r.Gap(); g < MinEvery {
		return Rule{}, i18n.ErrEnglish("assistant-schedule.cron_often", i18n.Args{"cron": q, "gap": g, "min": MinEvery})
	}
	if spec.Next(time.Now().UTC()).IsZero() {
		return Rule{}, i18n.ErrEnglish("assistant-schedule.cron_never", i18n.Args{"cron": q})
	}
	return r, nil
}

func cronFieldError(q string, written []string, fields [5]string) error {
	for i := range fields {
		probe := []string{"*", "*", "*", "*", "*"}
		probe[i] = fields[i]
		if _, err := cronParser.Parse(strings.Join(probe, " ")); err != nil {
			return i18n.ErrEnglish("assistant-schedule.cron_field", i18n.Args{"cron": q, "field": i18n.ErrEnglish(cronFields[i]),
				"value": strconv.Quote(written[i])})
		}
	}
	return i18n.ErrEnglish("assistant-schedule.cron_fields", i18n.Args{"cron": q, "n": len(written)})
}

func sundaySeven(f string) string {
	items := strings.Split(f, ",")
	for i, it := range items {
		switch {
		case it == "7":
			items[i] = "0"
		case strings.HasSuffix(it, "-7") && !strings.Contains(it, "/"):
			items[i] = strings.TrimSuffix(it, "-7") + "-6,0"
		}
	}
	return strings.Join(items, ",")
}

// Gap is the fewest minutes between two consecutive runs.
func (c Rule) Gap() int {
	var mins []int
	for m := range 60 {
		if c.Spec.Minute&(1<<m) != 0 {
			mins = append(mins, m)
		}
	}
	g := 24 * 60
	for i := 1; i < len(mins); i++ {
		g = min(g, mins[i]-mins[i-1])
	}
	hours := c.Spec.Hour &^ cronStar
	if hours&(hours>>1) != 0 || hours&(1<<23) != 0 && hours&1 != 0 {
		g = min(g, 60-mins[len(mins)-1]+mins[0])
	}
	return g
}

// Next is the first run strictly after after in loc; zero when none in the next five years.
func (c Rule) Next(after time.Time, loc *time.Location) time.Time {
	w := wallClock(after, loc)
	for range 1000 {
		if w = c.Spec.Next(w); w.IsZero() {
			return time.Time{}
		}
		if at := WallInstant(w, loc); at.After(after) {
			return at
		}
	}
	return time.Time{}
}

// NextRuns are the n runs after after.
func (c Rule) NextRuns(after time.Time, loc *time.Location, n int) []time.Time {
	var out []time.Time
	for at := after; len(out) < n; {
		if at = c.Next(at, loc); at.IsZero() {
			break
		}
		out = append(out, at)
	}
	return out
}

func wallClock(t time.Time, loc *time.Location) time.Time {
	l := t.In(loc)
	return time.Date(l.Year(), l.Month(), l.Day(), l.Hour(), l.Minute(), l.Second(), l.Nanosecond(), time.UTC)
}

// WallInstant is when the wall clock in loc shows w (a minute written in UTC).
func WallInstant(w time.Time, loc *time.Location) time.Time {
	t := time.Date(w.Year(), w.Month(), w.Day(), w.Hour(), w.Minute(), 0, 0, loc)
	_, before := t.Add(-12 * time.Hour).Zone()
	if !shows(t, w, loc) {
		return time.Unix(w.Unix()-int64(before), 0).In(loc)
	}
	if _, off := t.Zone(); before > off {
		if e := t.Add(-time.Duration(before-off) * time.Second); shows(e, w, loc) {
			return e
		}
	}
	return t
}

func shows(t, w time.Time, loc *time.Location) bool {
	l := t.In(loc)
	return l.Year() == w.Year() && l.YearDay() == w.YearDay() && l.Hour() == w.Hour() && l.Minute() == w.Minute()
}

var cronDescriber = sync.OnceValue(func() *crondesc.ExpressionDescriptor {
	d, err := crondesc.NewDescriptor(crondesc.Use24HourTimeFormat(true),
		crondesc.SetLocales(crondesc.Locale_en, crondesc.Locale_zh_CN))
	if err != nil {
		return nil
	}
	return d
})

// Text is the expression in words in l; "" when unavailable.
func (c Rule) Text(l i18n.Lang) string {
	d := cronDescriber()
	dom, dow := c.Fields[2], c.Fields[4]
	plain := func(f string) bool { return f == "*" || f == "?" }
	if d == nil || !plain(dom) && !plain(dow) && (strings.HasPrefix(dom, "*") || strings.HasPrefix(dow, "*")) {
		return ""
	}
	locale := crondesc.Locale_en
	if l == i18n.ZhHans {
		locale = crondesc.Locale_zh_CN
	}
	s, err := d.ToDescription(strings.Join(c.Fields[:], " "), locale)
	if err != nil {
		return ""
	}
	return s
}

// TextOf is a stored expression in words in l; "" when invalid or unavailable.
func TextOf(expr string, l i18n.Lang) string {
	r, err := Parse(expr)
	if err != nil {
		return ""
	}
	return r.Text(l)
}

func runsText(runs []time.Time, loc *time.Location) string {
	parts := make([]string, len(runs))
	for i, at := range runs {
		parts[i] = at.In(loc).Format("01-02 15:04 Mon")
	}
	return strings.Join(parts, ", ")
}

func zoneName(loc *time.Location, now time.Time) string {
	return loc.String() + " (UTC" + now.In(loc).Format("-07:00") + ")"
}

// Reply formats a rule as schedule tool replies display it.
func Reply(r Rule, loc *time.Location, now time.Time) string {
	s := "cron `" + r.Expr + "`"
	if text := r.Text(i18n.En); text != "" {
		s += " (" + text + ")"
	}
	return s + " in " + zoneName(loc, now) + "; next runs " + runsText(r.NextRuns(now, loc, Runs), loc)
}
